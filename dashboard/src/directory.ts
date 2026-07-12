import { randomToken, sha256 } from "./crypto";
import { errorResponse, HttpError, json, readJson } from "./http";
import { JsonStore } from "./store";
import type { DeviceAuthorizationResult, PendingDeviceAuthorization } from "./types";

const DEVICE_AUTHORIZATION_TTL_MS = 10 * 60 * 1000;
const USER_CODE_ALPHABET = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789";

export class NetworkDirectory {
  constructor(private readonly store: JsonStore) {}

  async fetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
    const request = input instanceof Request && init === undefined ? input : new Request(input, init);
    try {
      const url = new URL(request.url);
      if (url.pathname === "/internal/networks" && request.method === "GET") {
        return json({ networks: this.store.listNetworks() });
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
      throw new HttpError(404, "route not found");
    } catch (error) {
      return errorResponse(error);
    }
  }

  private async startDeviceAuthorization(request: Request): Promise<Response> {
    const input = await readJson<{ publicKey?: unknown; nodeName?: unknown }>(request);
    if (typeof input.publicKey !== "string" || typeof input.nodeName !== "string") {
      throw new HttpError(400, "device authorization payload is incomplete");
    }
    const deviceCode = randomToken();
    const deviceCodeHash = await sha256(deviceCode);
    const userCode = this.uniqueUserCode();
    const now = Date.now();
    const pending: PendingDeviceAuthorization = {
      deviceCodeHash,
      userCode,
      publicKey: input.publicKey,
      nodeName: input.nodeName,
      createdAt: new Date(now).toISOString(),
      expiresAt: new Date(now + DEVICE_AUTHORIZATION_TTL_MS).toISOString(),
    };
    await this.store.putPending(pending);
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
    await this.store.putPending(pending);
    return json({ status: "approved" });
  }

  private async pollDeviceAuthorization(request: Request): Promise<Response> {
    const input = await readJson<{ deviceCode?: unknown }>(request);
    if (typeof input.deviceCode !== "string" || input.deviceCode.length === 0) {
      throw new HttpError(400, "device_code is required");
    }
    const deviceCodeHash = await sha256(input.deviceCode);
    const pending = this.store.getPending(deviceCodeHash);
    if (!pending) {
      throw new HttpError(400, "device authorization is invalid or expired");
    }
    if (Date.parse(pending.expiresAt) <= Date.now()) {
      await this.store.deletePending(deviceCodeHash, pending.userCode);
      throw new HttpError(400, "device authorization expired");
    }
    if (!pending.result) {
      return json({ status: "authorization_pending" }, 202);
    }
    await this.store.deletePending(deviceCodeHash, pending.userCode);
    return json(pending.result);
  }

  private async pendingByUserCode(rawUserCode: string): Promise<PendingDeviceAuthorization> {
    const userCode = rawUserCode.trim().toUpperCase();
    const deviceCodeHash = this.store.getDeviceHashByUserCode(userCode);
    if (!deviceCodeHash) {
      throw new HttpError(404, "device authorization request not found");
    }
    const pending = this.store.getPending(deviceCodeHash);
    if (!pending || Date.parse(pending.expiresAt) <= Date.now()) {
      if (pending) {
        await this.store.deletePending(deviceCodeHash, userCode);
      }
      throw new HttpError(410, "device authorization request expired");
    }
    return pending;
  }

  private uniqueUserCode(): string {
    for (let attempt = 0; attempt < 8; attempt += 1) {
      const random = crypto.getRandomValues(new Uint8Array(8));
      let code = "";
      for (const value of random) {
        code += USER_CODE_ALPHABET[value % USER_CODE_ALPHABET.length];
      }
      const formatted = `${code.slice(0, 4)}-${code.slice(4)}`;
      if (!this.store.getDeviceHashByUserCode(formatted)) {
        return formatted;
      }
    }
    throw new HttpError(503, "unable to allocate a device authorization code");
  }
}
