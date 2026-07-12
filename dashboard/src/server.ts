import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import { resolve } from "node:path";

import { WebSocketServer } from "ws";

import { HttpError } from "./http";
import { createApplication } from "./index";
import { JsonStore } from "./store";
import type { Env } from "./types";

const MAX_REQUEST_BODY_BYTES = 64 * 1024;
const NETWORK_CONNECT_PATTERN = /^\/v1\/networks\/([0-9a-f-]{36})\/connect$/u;

const env: Env = {
  ...process.env,
  HOST: process.env.HOST ?? "0.0.0.0",
  PORT: process.env.PORT ?? "8787",
  DATA_FILE: process.env.DATA_FILE ?? "./data/netscale.json",
  STUN_SERVERS: process.env.STUN_SERVERS ?? "stun.l.google.com:19302",
  DEFAULT_INTERFACE: process.env.DEFAULT_INTERFACE ?? "netscale0",
  LISTEN_PORT: process.env.LISTEN_PORT ?? "51820",
  MTU: process.env.MTU ?? "1420",
  KEEPALIVE_SECONDS: process.env.KEEPALIVE_SECONDS ?? "25",
  LEASE_SECONDS: process.env.LEASE_SECONDS ?? "90",
  MAX_RELAY_PACKET_BYTES: process.env.MAX_RELAY_PACKET_BYTES ?? "65535",
  MAX_RELAY_BYTES_PER_MINUTE: process.env.MAX_RELAY_BYTES_PER_MINUTE ?? "67108864",
};

const store = new JsonStore(resolve(env.DATA_FILE!));
await store.load();
const app = createApplication(env, store);
const webSockets = new WebSocketServer({ noServer: true, maxPayload: 128 * 1024 });

const server = createServer(async (request, response) => {
  try {
    const webRequest = await toWebRequest(request, env);
    await sendResponse(response, await app.fetch(webRequest));
  } catch (error) {
    const status = error instanceof HttpError ? error.status : 500;
    if (!(error instanceof HttpError)) {
      console.error("request failed", error);
    }
    response.writeHead(status, { "Content-Type": "application/json; charset=utf-8", "Cache-Control": "no-store" });
    const message = error instanceof HttpError ? error.message : "internal server error";
    response.end(JSON.stringify({ error: message }));
  }
});

server.on("upgrade", async (request, socket, head) => {
  try {
    const webRequest = await toWebRequest(request, env, false);
    const match = NETWORK_CONNECT_PATTERN.exec(new URL(webRequest.url).pathname);
    if (!match?.[1]) {
      throw new HttpError(404, "route not found");
    }
    const room = app.rooms.get(match[1]);
    const prepared = await room.prepareConnection(webRequest);
    webSockets.handleUpgrade(request, socket, head, (webSocket) => {
      void room.acceptConnection(webSocket, prepared).catch((error) => {
        console.error("websocket initialization failed", error);
        webSocket.close(1011, "connection initialization failed");
      });
    });
  } catch (error) {
    const status = error instanceof HttpError ? error.status : 500;
    const message = error instanceof HttpError ? error.message : "internal server error";
    socket.write(
      `HTTP/1.1 ${status} ${statusText(status)}\r\nContent-Type: application/json\r\nConnection: close\r\n\r\n${JSON.stringify({ error: message })}`,
    );
    socket.destroy();
  }
});

const maintenance = setInterval(() => {
  void Promise.all([app.rooms.sweepExpired(), store.cleanupExpiredPending()]).catch((error) => {
    console.error("maintenance failed", error);
  });
}, 5_000);
maintenance.unref();

const port = positiveInteger(env.PORT, 8787);
server.listen(port, env.HOST, () => {
  console.log(`netscale control server listening on http://${env.HOST}:${port}`);
});

for (const signal of ["SIGINT", "SIGTERM"] as const) {
  process.on(signal, () => {
    clearInterval(maintenance);
    for (const client of webSockets.clients) {
      client.close(1001, "server shutting down");
    }
    server.close(() => process.exit(0));
  });
}

async function toWebRequest(request: IncomingMessage, config: Env, includeBody = true): Promise<Request> {
  const headers = new Headers();
  for (const [name, value] of Object.entries(request.headers)) {
    if (Array.isArray(value)) {
      for (const item of value) headers.append(name, item);
    } else if (value !== undefined) {
      headers.set(name, value);
    }
  }
  const url = externalURL(request, config);
  const method = request.method ?? "GET";
  let body: string | undefined;
  if (includeBody && method !== "GET" && method !== "HEAD") {
    body = (await readBody(request)).toString("utf8");
  }
  return new Request(url, { method, headers, body });
}

function externalURL(request: IncomingMessage, config: Env): URL {
  if (config.PUBLIC_URL) {
    return new URL(request.url ?? "/", ensureTrailingSlash(config.PUBLIC_URL));
  }
  const protocol = firstHeader(request.headers["x-forwarded-proto"]) ?? "http";
  const host = firstHeader(request.headers["x-forwarded-host"]) ?? request.headers.host ?? "127.0.0.1";
  return new URL(request.url ?? "/", `${protocol}://${host}`);
}

async function readBody(request: IncomingMessage): Promise<Buffer> {
  const chunks: Buffer[] = [];
  let total = 0;
  for await (const chunk of request) {
    const buffer = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk);
    total += buffer.byteLength;
    if (total > MAX_REQUEST_BODY_BYTES) {
      throw new HttpError(413, "request body is too large");
    }
    chunks.push(buffer);
  }
  return Buffer.concat(chunks);
}

async function sendResponse(response: ServerResponse, webResponse: Response): Promise<void> {
  for (const [name, value] of webResponse.headers) {
    response.setHeader(name, value);
  }
  response.statusCode = webResponse.status;
  response.end(webResponse.body ? Buffer.from(await webResponse.arrayBuffer()) : undefined);
}

function firstHeader(value: string | string[] | undefined): string | undefined {
  const first = Array.isArray(value) ? value[0] : value;
  return first?.split(",", 1)[0]?.trim();
}

function ensureTrailingSlash(value: string): string {
  return value.endsWith("/") ? value : `${value}/`;
}

function positiveInteger(value: string | undefined, fallback: number): number {
  const parsed = Number(value);
  return Number.isInteger(parsed) && parsed > 0 ? parsed : fallback;
}

function statusText(status: number): string {
  const messages: Record<number, string> = {
    400: "Bad Request",
    401: "Unauthorized",
    404: "Not Found",
    413: "Payload Too Large",
  };
  return messages[status] ?? "Internal Server Error";
}
