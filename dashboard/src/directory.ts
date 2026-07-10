import { randomToken, sha256 } from "./crypto";
import { errorResponse, HttpError, json, readJson } from "./http";
import type {
  DeviceAuthorizationResult,
  Env,
  NetworkMetadata,
  PendingDeviceAuthorization,
} from "./types";

const NETWORK_KEY_PREFIX = "network:";
const DEVICE_KEY_PREFIX = "device:";
const USER_CODE_KEY_PREFIX = "user-code:";
const DEVICE_AUTHORIZATION_TTL_MS = 10 * 60 * 1000;
const USER_CODE_ALPHABET = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789";

export class NetworkDirectory implements DurableObject {
  constructor(
    private readonly ctx: DurableObjectState,
    _env: Env,
  ) {}

  async fetch(request: Request): Promise<Response> {
    try {
      const url = new URL(request.url);
      if (url.pathname === "/internal/networks" && request.method === "GET") {
        return this.listNetworks();
      }
      if (url.pathname === "/internal/networks" && request.method === "PUT") {
        return this.putNetwork(request);
      }
      if (url.pathname === "/internal/device/start" && request.method === "POST") {
        return this.startDeviceAuthorization(request);
      }
      if (url.pathname === "/internal/device/request" && request.method === "GET") {
        return this.deviceAuthorizationRequest(url.searchParams.get("user_code") ?? "");
      }
      if (url.pathname === "/internal/device/complete" && request.method === "POST") {
        return this.completeDeviceAuthorization(request);
      }
      if (url.pathname === "/internal/device/poll" && request.method === "POST") {
        return this.pollDeviceAuthorization(request);
      }

      const match = /^\/internal\/networks\/([0-9a-f-]+)$/u.exec(url.pathname);
      if (match?.[1] && request.method === "DELETE") {
        await this.ctx.storage.delete(`${NETWORK_KEY_PREFIX}${match[1]}`);
        return json({ status: "ok" });
      }
      throw new HttpError(404, "route not found");
    } catch (error) {
      return errorResponse(error);
    }
  }

  async alarm(): Promise<void> {
    const now = Date.now();
    const pending = await this.ctx.storage.list<PendingDeviceAuthorization>({ prefix: DEVICE_KEY_PREFIX });
    for (const [key, authorization] of pending) {
      if (Date.parse(authorization.expiresAt) > now) {
        continue;
      }
      await this.ctx.storage.delete([key, `${USER_CODE_KEY_PREFIX}${authorization.userCode}`]);
    }
    await this.scheduleAuthorizationAlarm();
  }

  private async listNetworks(): Promise<Response> {
    const stored = await this.ctx.storage.list<NetworkMetadata>({ prefix: NETWORK_KEY_PREFIX });
    const networks = [...stored.values()].sort((left, right) => left.createdAt.localeCompare(right.createdAt));
    return json({ networks });
  }

  private async putNetwork(request: Request): Promise<Response> {
    const network = await readJson<NetworkMetadata>(request);
    if (!network.networkId || !network.name || !network.cidr || !network.createdAt || !network.updatedAt) {
      throw new HttpError(400, "network metadata is incomplete");
    }
    await this.ctx.storage.put(`${NETWORK_KEY_PREFIX}${network.networkId}`, network);
    return json({ network });
  }

  private async startDeviceAuthorization(request: Request): Promise<Response> {
    const input = await readJson<{ publicKey?: unknown; nodeName?: unknown }>(request);
    if (typeof input.publicKey !== "string" || typeof input.nodeName !== "string") {
      throw new HttpError(400, "device authorization payload is incomplete");
    }
    const deviceCode = randomToken();
    const deviceCodeHash = await sha256(deviceCode);
    const userCode = await this.uniqueUserCode();
    const now = Date.now();
    const pending: PendingDeviceAuthorization = {
      deviceCodeHash,
      userCode,
      publicKey: input.publicKey,
      nodeName: input.nodeName,
      createdAt: new Date(now).toISOString(),
      expiresAt: new Date(now + DEVICE_AUTHORIZATION_TTL_MS).toISOString(),
    };
    await this.ctx.storage.put({
      [`${DEVICE_KEY_PREFIX}${deviceCodeHash}`]: pending,
      [`${USER_CODE_KEY_PREFIX}${userCode}`]: deviceCodeHash,
    });
    await this.scheduleAuthorizationAlarm(Date.parse(pending.expiresAt));
    return json({
      device_code: deviceCode,
      user_code: userCode,
      expires_in: DEVICE_AUTHORIZATION_TTL_MS / 1000,
      interval: 2,
    });
  }

  private async deviceAuthorizationRequest(userCode: string): Promise<Response> {
    const pending = await this.pendingByUserCode(userCode);
    return json({
      user_code: pending.userCode,
      public_key: pending.publicKey,
      node_name: pending.nodeName,
      expires_at: pending.expiresAt,
      approved: Boolean(pending.result),
    });
  }

  private async completeDeviceAuthorization(request: Request): Promise<Response> {
    const input = await readJson<{ userCode?: unknown; result?: DeviceAuthorizationResult }>(request);
    if (typeof input.userCode !== "string" || !input.result) {
      throw new HttpError(400, "device authorization result is incomplete");
    }
    const pending = await this.pendingByUserCode(input.userCode);
    if (pending.result) {
      throw new HttpError(409, "device authorization has already been completed");
    }
    pending.result = input.result;
    await this.ctx.storage.put(`${DEVICE_KEY_PREFIX}${pending.deviceCodeHash}`, pending);
    return json({ status: "approved" });
  }

  private async pollDeviceAuthorization(request: Request): Promise<Response> {
    const input = await readJson<{ deviceCode?: unknown }>(request);
    if (typeof input.deviceCode !== "string" || input.deviceCode.length === 0) {
      throw new HttpError(400, "device_code is required");
    }
    const deviceCodeHash = await sha256(input.deviceCode);
    const key = `${DEVICE_KEY_PREFIX}${deviceCodeHash}`;
    const pending = await this.ctx.storage.get<PendingDeviceAuthorization>(key);
    if (!pending) {
      throw new HttpError(400, "device authorization is invalid or expired");
    }
    if (Date.parse(pending.expiresAt) <= Date.now()) {
      await this.ctx.storage.delete([key, `${USER_CODE_KEY_PREFIX}${pending.userCode}`]);
      throw new HttpError(400, "device authorization expired");
    }
    if (!pending.result) {
      return json({ status: "authorization_pending" }, 202);
    }
    await this.ctx.storage.delete([key, `${USER_CODE_KEY_PREFIX}${pending.userCode}`]);
    return json(pending.result);
  }

  private async pendingByUserCode(rawUserCode: string): Promise<PendingDeviceAuthorization> {
    const userCode = rawUserCode.trim().toUpperCase();
    const deviceCodeHash = await this.ctx.storage.get<string>(`${USER_CODE_KEY_PREFIX}${userCode}`);
    if (!deviceCodeHash) {
      throw new HttpError(404, "device authorization request not found");
    }
    const pending = await this.ctx.storage.get<PendingDeviceAuthorization>(`${DEVICE_KEY_PREFIX}${deviceCodeHash}`);
    if (!pending || Date.parse(pending.expiresAt) <= Date.now()) {
      if (pending) {
        await this.ctx.storage.delete([
          `${DEVICE_KEY_PREFIX}${deviceCodeHash}`,
          `${USER_CODE_KEY_PREFIX}${userCode}`,
        ]);
      }
      throw new HttpError(410, "device authorization request expired");
    }
    return pending;
  }

  private async uniqueUserCode(): Promise<string> {
    for (let attempt = 0; attempt < 8; attempt += 1) {
      const random = crypto.getRandomValues(new Uint8Array(8));
      let code = "";
      for (const value of random) {
        code += USER_CODE_ALPHABET[value % USER_CODE_ALPHABET.length];
      }
      const formatted = `${code.slice(0, 4)}-${code.slice(4)}`;
      if (!(await this.ctx.storage.get(`${USER_CODE_KEY_PREFIX}${formatted}`))) {
        return formatted;
      }
    }
    throw new HttpError(503, "unable to allocate a device authorization code");
  }

  private async scheduleAuthorizationAlarm(candidate?: number): Promise<void> {
    let next = candidate;
    if (next === undefined) {
      const pending = await this.ctx.storage.list<PendingDeviceAuthorization>({ prefix: DEVICE_KEY_PREFIX });
      next = [...pending.values()].reduce<number | undefined>((current, authorization) => {
        const expiresAt = Date.parse(authorization.expiresAt);
        return current === undefined || expiresAt < current ? expiresAt : current;
      }, undefined);
    }
    if (next === undefined) {
      await this.ctx.storage.deleteAlarm();
      return;
    }
    const existing = await this.ctx.storage.getAlarm();
    if (existing === null || existing <= Date.now() || next < existing) {
      await this.ctx.storage.setAlarm(next);
    }
  }
}
