import { constantTimeEqual, randomToken, sha256 } from "./crypto";
import { NetworkDirectory } from "./directory";
import { errorResponse, HttpError, internalRequest, json, readJson, bearerToken } from "./http";
import { parseIPv4Cidr } from "./ip";
import { normalizeNodeName, normalizePublicKey } from "./protocol";
import { NetworkRoom } from "./room";
import type {
  DeviceAuthorizationResult,
  Env,
  NetworkMetadata,
  PublicNode,
  StoredNetwork,
} from "./types";

export { NetworkDirectory, NetworkRoom };

const API_VERSION = "v1";
const NETWORK_ID_PATTERN = "[0-9a-f-]{36}";

export default {
  async fetch(request: Request, env: Env): Promise<Response> {
    try {
      return await route(request, env);
    } catch (error) {
      return errorResponse(error);
    }
  },
} satisfies ExportedHandler<Env>;

async function route(request: Request, env: Env): Promise<Response> {
  const url = new URL(request.url);
  if (url.pathname === "/" && request.method === "GET") {
    return json({
      service: "netscale-dashboard",
      api_version: API_VERSION,
      status: "ok",
    });
  }
  if (url.pathname === "/v1/health" && request.method === "GET") {
    return json({
      status: "ok",
      service: "netscale-dashboard",
      api_version: API_VERSION,
      stun_servers: stunServers(env),
    });
  }
  if (url.pathname === "/v1/device/start" && request.method === "POST") {
    return startDeviceAuthorization(request, env);
  }
  if (url.pathname === "/v1/device/token" && request.method === "POST") {
    return pollDeviceAuthorization(request, env);
  }
  if (url.pathname === "/activate" && request.method === "GET") {
    return showDeviceAuthorization(request, env);
  }
  if (url.pathname === "/v1/device/authorize" && request.method === "POST") {
    return authorizeDevice(request, env);
  }

  if (url.pathname.startsWith("/v1/admin/")) {
    requireAdmin(request, env);
    return routeAdmin(request, env, url);
  }

  const connectMatch = new RegExp(`^/v1/networks/(${NETWORK_ID_PATTERN})/connect$`, "u").exec(url.pathname);
  if (connectMatch?.[1] && request.method === "GET") {
    return roomStub(env, connectMatch[1]).fetch(internalRequest(request, "/internal/connect", true));
  }

  throw new HttpError(404, "route not found");
}

async function routeAdmin(request: Request, env: Env, url: URL): Promise<Response> {
  if (url.pathname === "/v1/admin/networks" && request.method === "GET") {
    return directoryStub(env).fetch("https://directory/internal/networks");
  }
  if (url.pathname === "/v1/admin/networks" && request.method === "POST") {
    return createNetwork(request, env);
  }

  const networkMatch = new RegExp(`^/v1/admin/networks/(${NETWORK_ID_PATTERN})$`, "u").exec(url.pathname);
  if (networkMatch?.[1] && request.method === "GET") {
    return roomStub(env, networkMatch[1]).fetch("https://room/internal/snapshot");
  }
  if (networkMatch?.[1] && request.method === "DELETE") {
    return deleteNetwork(env, networkMatch[1]);
  }

  const rotateMatch = new RegExp(
    `^/v1/admin/networks/(${NETWORK_ID_PATTERN})/rotate-join-token$`,
    "u",
  ).exec(url.pathname);
  if (rotateMatch?.[1] && request.method === "POST") {
    return rotateJoinToken(env, rotateMatch[1]);
  }

  const revokeMatch = new RegExp(
    `^/v1/admin/networks/(${NETWORK_ID_PATTERN})/nodes/([0-9a-fA-F]{64})$`,
    "u",
  ).exec(url.pathname);
  if (revokeMatch?.[1] && revokeMatch[2] && request.method === "DELETE") {
    return roomStub(env, revokeMatch[1]).fetch(
      new Request(`https://room/internal/nodes/${revokeMatch[2].toLowerCase()}`, { method: "DELETE" }),
    );
  }

  throw new HttpError(404, "route not found");
}

async function createNetwork(request: Request, env: Env): Promise<Response> {
  const input = await readJson<{ name?: unknown; cidr?: unknown }>(request);
  const name = typeof input.name === "string" ? input.name.trim() : "";
  if (name.length === 0 || name.length > 128) {
    throw new HttpError(400, "name must contain between 1 and 128 characters");
  }
  if (typeof input.cidr !== "string") {
    throw new HttpError(400, "cidr is required");
  }
  const cidr = parseIPv4Cidr(input.cidr).cidr;
  const networkId = crypto.randomUUID();
  const joinToken = randomToken();
  const now = new Date().toISOString();
  const stored: StoredNetwork = {
    networkId,
    name,
    cidr,
    joinTokenHash: await sha256(joinToken),
    createdAt: now,
    updatedAt: now,
  };

  const room = roomStub(env, networkId);
  const initialized = await room.fetch("https://room/internal/initialize", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(stored),
  });
  if (!initialized.ok) {
    return initialized;
  }
  const metadata = publicMetadata(stored);
  const indexed = await putDirectoryNetwork(env, metadata);
  if (!indexed.ok) {
    await room.fetch("https://room/internal/delete", { method: "DELETE" });
    return indexed;
  }

  const publicURL = new URL(request.url);
  publicURL.protocol = publicURL.protocol === "https:" ? "wss:" : "ws:";
  publicURL.pathname = `/v1/networks/${networkId}/connect`;
  publicURL.search = "";
  return json(
    {
      network: metadata,
      invite_code: `${networkId}.${joinToken}`,
      connect_url: publicURL.toString(),
    },
    201,
  );
}

async function rotateJoinToken(env: Env, networkId: string): Promise<Response> {
  const joinToken = randomToken();
  const room = roomStub(env, networkId);
  const response = await room.fetch("https://room/internal/rotate-join-token", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ joinTokenHash: await sha256(joinToken) }),
  });
  if (!response.ok) {
    return response;
  }
  const payload = (await response.json()) as { network: NetworkMetadata };
  const indexed = await putDirectoryNetwork(env, payload.network);
  if (!indexed.ok) {
    return indexed;
  }
  return json({
    network: payload.network,
    invite_code: `${networkId}.${joinToken}`,
  });
}

async function startDeviceAuthorization(request: Request, env: Env): Promise<Response> {
  const input = await readJson<{ public_key?: unknown; node_name?: unknown }>(request);
  const publicKey = normalizePublicKey(input.public_key);
  const nodeName = normalizeNodeName(input.node_name);
  const response = await directoryStub(env).fetch("https://directory/internal/device/start", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ publicKey, nodeName }),
  });
  if (!response.ok) {
    return response;
  }
  const payload = (await response.json()) as {
    device_code: string;
    user_code: string;
    expires_in: number;
    interval: number;
  };
  const verificationURL = new URL("/activate", request.url);
  verificationURL.searchParams.set("user_code", payload.user_code);
  return json({
    ...payload,
    verification_uri: new URL("/activate", request.url).toString(),
    verification_uri_complete: verificationURL.toString(),
  });
}

async function pollDeviceAuthorization(request: Request, env: Env): Promise<Response> {
  const input = await readJson<{ device_code?: unknown }>(request);
  return directoryStub(env).fetch("https://directory/internal/device/poll", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ deviceCode: input.device_code }),
  });
}

async function showDeviceAuthorization(request: Request, env: Env): Promise<Response> {
  const userCode = new URL(request.url).searchParams.get("user_code")?.trim().toUpperCase() ?? "";
  if (!userCode) {
    return authorizationPage({ error: "Missing device code." }, 400);
  }
  const response = await directoryStub(env).fetch(
    `https://directory/internal/device/request?user_code=${encodeURIComponent(userCode)}`,
  );
  if (!response.ok) {
    return authorizationPage({ error: "This device request is invalid or expired." }, response.status);
  }
  const pending = (await response.json()) as {
    user_code: string;
    public_key: string;
    node_name: string;
    approved: boolean;
  };
  if (pending.approved) {
    return authorizationPage({ success: true });
  }
  return authorizationPage({
    userCode: pending.user_code,
    nodeName: pending.node_name,
    publicKey: pending.public_key,
  });
}

async function authorizeDevice(request: Request, env: Env): Promise<Response> {
  const form = await request.formData();
  const userCode = String(form.get("user_code") ?? "").trim().toUpperCase();
  const inviteCode = String(form.get("invite_code") ?? "").trim();
  try {
    const pendingResponse = await directoryStub(env).fetch(
      `https://directory/internal/device/request?user_code=${encodeURIComponent(userCode)}`,
    );
    if (!pendingResponse.ok) {
      throw new HttpError(pendingResponse.status, "This device request is invalid or expired.");
    }
    const pending = (await pendingResponse.json()) as {
      public_key: string;
      node_name: string;
    };
    const { networkId, joinToken } = parseInviteCode(inviteCode);
    const enrolled = await roomStub(env, networkId).fetch("https://room/internal/enroll", {
      method: "POST",
      headers: {
        Authorization: `Bearer ${joinToken}`,
        "Content-Type": "application/json",
      },
      body: JSON.stringify({
        public_key: pending.public_key,
        node_name: pending.node_name,
      }),
    });
    if (!enrolled.ok) {
      const payload = (await enrolled.json()) as { error?: string };
      throw new HttpError(enrolled.status, payload.error ?? "Unable to enroll this device.");
    }
    const enrollment = (await enrolled.json()) as {
      network: NetworkMetadata;
      node: PublicNode;
      device_token: string;
    };
    const baseURL = new URL(request.url);
    baseURL.pathname = "";
    baseURL.search = "";
    baseURL.hash = "";
    const websocketURL = new URL(`/v1/networks/${networkId}/connect`, baseURL);
    websocketURL.protocol = websocketURL.protocol === "https:" ? "wss:" : "ws:";
    const result: DeviceAuthorizationResult = {
      control_url: baseURL.toString().replace(/\/$/u, ""),
      websocket_url: websocketURL.toString(),
      device_token: enrollment.device_token,
      network: enrollment.network,
      node: enrollment.node,
      stun_servers: stunServers(env),
      settings: {
        interface_name: env.DEFAULT_INTERFACE?.trim() || "netscale0",
        listen_port: positiveInteger(env.LISTEN_PORT, 51820),
        mtu: positiveInteger(env.MTU, 1420),
        persistent_keepalive_seconds: positiveInteger(env.KEEPALIVE_SECONDS, 25),
      },
    };
    const completed = await directoryStub(env).fetch("https://directory/internal/device/complete", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ userCode, result }),
    });
    if (!completed.ok) {
      throw new HttpError(completed.status, "Unable to complete device authorization.");
    }
    return authorizationPage({ success: true });
  } catch (error) {
    const message = error instanceof Error ? error.message : "Unable to authorize this device.";
    return authorizationPage({ userCode, error: message }, error instanceof HttpError ? error.status : 400);
  }
}

async function deleteNetwork(env: Env, networkId: string): Promise<Response> {
  const roomResponse = await roomStub(env, networkId).fetch("https://room/internal/delete", {
    method: "DELETE",
  });
  if (!roomResponse.ok) {
    return roomResponse;
  }
  const directoryResponse = await directoryStub(env).fetch(`https://directory/internal/networks/${networkId}`, {
    method: "DELETE",
  });
  if (!directoryResponse.ok) {
    return directoryResponse;
  }
  return json({ status: "ok" });
}

function requireAdmin(request: Request, env: Env): void {
  const expected = env.ADMIN_TOKEN?.trim() ?? "";
  if (!expected) {
    throw new HttpError(503, "ADMIN_TOKEN secret is not configured");
  }
  const actual = bearerToken(request);
  if (!actual || !constantTimeEqual(actual, expected)) {
    throw new HttpError(401, "invalid administrator token");
  }
}

function directoryStub(env: Env): DurableObjectStub {
  return env.NETWORK_DIRECTORY.get(env.NETWORK_DIRECTORY.idFromName("global"));
}

function roomStub(env: Env, networkId: string): DurableObjectStub {
  return env.NETWORK_ROOMS.get(env.NETWORK_ROOMS.idFromName(networkId));
}

function putDirectoryNetwork(env: Env, network: NetworkMetadata): Promise<Response> {
  return directoryStub(env).fetch("https://directory/internal/networks", {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(network),
  });
}

function publicMetadata(network: StoredNetwork): NetworkMetadata {
  return {
    networkId: network.networkId,
    name: network.name,
    cidr: network.cidr,
    createdAt: network.createdAt,
    updatedAt: network.updatedAt,
  };
}

function parseInviteCode(value: string): { networkId: string; joinToken: string } {
  const separator = value.indexOf(".");
  const networkId = value.slice(0, separator);
  const joinToken = value.slice(separator + 1);
  if (separator <= 0 || !new RegExp(`^${NETWORK_ID_PATTERN}$`, "u").test(networkId) || joinToken.length < 32) {
    throw new HttpError(400, "Network invite code is invalid.");
  }
  return { networkId, joinToken };
}

function stunServers(env: Env): string[] {
  return (env.STUN_SERVERS ?? "")
    .split(",")
    .map((server) => server.trim())
    .filter(Boolean);
}

function positiveInteger(value: string | undefined, fallback: number): number {
  const parsed = Number(value);
  return Number.isInteger(parsed) && parsed > 0 ? parsed : fallback;
}

function authorizationPage(
  state: {
    userCode?: string;
    nodeName?: string;
    publicKey?: string;
    error?: string;
    success?: boolean;
  },
  status = 200,
): Response {
  const content = state.success
    ? `<main><div class="mark">N</div><h1>Device approved</h1><p>You can return to the terminal.</p></main>`
    : `<main>
        <div class="mark">N</div>
        <h1>Approve device</h1>
        ${state.nodeName ? `<dl><dt>Device</dt><dd>${escapeHTML(state.nodeName)}</dd><dt>Key</dt><dd class="key">${escapeHTML(state.publicKey?.slice(0, 16) ?? "")}...</dd></dl>` : ""}
        ${state.error ? `<p class="error">${escapeHTML(state.error)}</p>` : ""}
        <form method="post" action="/v1/device/authorize">
          <input type="hidden" name="user_code" value="${escapeHTML(state.userCode ?? "")}">
          <label for="invite_code">Network invite code</label>
          <input id="invite_code" name="invite_code" autocomplete="off" required autofocus>
          <button type="submit">Approve</button>
        </form>
      </main>`;
  return new Response(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>netscale authorization</title><style>
:root{color-scheme:light dark;font-family:Inter,ui-sans-serif,system-ui,sans-serif;background:#f7f8fa;color:#181b20}
*{box-sizing:border-box}body{margin:0;min-height:100vh;display:grid;place-items:center;padding:24px;background:#f7f8fa}
main{width:min(100%,420px)}.mark{width:40px;height:40px;display:grid;place-items:center;background:#176b4d;color:white;font-weight:800;border-radius:8px;margin-bottom:28px}
h1{font-size:28px;line-height:1.15;margin:0 0 12px;letter-spacing:0}p{color:#59616c;line-height:1.5;margin:0 0 24px}
dl{display:grid;grid-template-columns:72px 1fr;gap:8px 12px;margin:24px 0;padding:16px 0;border-block:1px solid #d9dde3}dt{color:#6a727d}dd{margin:0}.key{font-family:ui-monospace,monospace}
label{display:block;font-size:14px;font-weight:650;margin-bottom:8px}input{width:100%;height:44px;border:1px solid #aeb5bf;border-radius:6px;padding:0 12px;background:white;color:#181b20;font:inherit}
input:focus{outline:3px solid #b9ddcf;border-color:#176b4d}button{width:100%;height:44px;margin-top:14px;border:0;border-radius:6px;background:#176b4d;color:white;font:inherit;font-weight:700;cursor:pointer}
button:hover{background:#12563e}.error{color:#a12828;background:#fbeaea;border-left:3px solid #c23a3a;padding:10px 12px;margin:20px 0}
@media(prefers-color-scheme:dark){:root,body{background:#111418;color:#f1f3f5}p,dt{color:#aeb5bf}dl{border-color:#343a42}input{background:#1b2026;color:#f1f3f5;border-color:#59616c}.error{background:#351d20;color:#ffb4b4}}
</style></head><body>${content}</body></html>`, {
    status,
    headers: { "Content-Type": "text/html; charset=utf-8", "Cache-Control": "no-store" },
  });
}

function escapeHTML(value: string): string {
  return value.replace(/[&<>"']/gu, (character) => ({
    "&": "&amp;",
    "<": "&lt;",
    ">": "&gt;",
    '"': "&quot;",
    "'": "&#39;",
  })[character] ?? character);
}
