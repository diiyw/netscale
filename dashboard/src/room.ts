import { allocateIPv4 } from "./ip";
import { constantTimeEqual, randomToken, sha256 } from "./crypto";
import { bearerToken, errorResponse, HttpError, json, readJson } from "./http";
import {
  decodeRelayFrame,
  encodeRelayFrame,
  MAX_CONTROL_MESSAGE_BYTES,
  normalizeCandidates,
  normalizeNodeName,
  normalizePublicKey,
} from "./protocol";
import type {
  Env,
  NetworkMetadata,
  NodeRecord,
  PublicNode,
  SessionAttachment,
  StoredNetwork,
} from "./types";

const META_KEY = "meta";
const NODE_PREFIX = "node:";
const DEFAULT_LEASE_SECONDS = 90;
const DEFAULT_MAX_RELAY_PACKET_BYTES = 65_535;
const DEFAULT_MAX_RELAY_BYTES_PER_MINUTE = 64 * 1024 * 1024;
const SOCKET_OPEN = 1;

interface RelayWindow {
  startedAt: number;
  bytes: number;
}

interface ControlMessage {
  type?: unknown;
  [key: string]: unknown;
}

export class NetworkRoom implements DurableObject {
  private readonly relayWindows = new Map<string, RelayWindow>();
  private readonly lastRelayTouches = new Map<string, number>();

  constructor(
    private readonly ctx: DurableObjectState,
    private readonly env: Env,
  ) {}

  async fetch(request: Request): Promise<Response> {
    try {
      const url = new URL(request.url);
      if (url.pathname === "/internal/initialize" && request.method === "POST") {
        return this.initialize(request);
      }
      if (url.pathname === "/internal/enroll" && request.method === "POST") {
        return this.enroll(request);
      }
      if (url.pathname === "/internal/connect" && request.method === "GET") {
        return this.connectWebSocket(request);
      }
      if (url.pathname === "/internal/snapshot" && request.method === "GET") {
        return this.snapshot();
      }
      if (url.pathname === "/internal/rotate-join-token" && request.method === "POST") {
        return this.rotateJoinToken(request);
      }
      if (url.pathname === "/internal/delete" && request.method === "DELETE") {
        return this.deleteNetwork();
      }

      const revokeMatch = /^\/internal\/nodes\/([0-9a-f]{64})$/u.exec(url.pathname);
      if (revokeMatch?.[1] && request.method === "DELETE") {
        return this.revokeNode(revokeMatch[1]);
      }
      throw new HttpError(404, "route not found");
    } catch (error) {
      return errorResponse(error);
    }
  }

  async webSocketMessage(socket: WebSocket, message: string | ArrayBuffer): Promise<void> {
    try {
      const attachment = this.attachment(socket);
      if (typeof message === "string") {
        await this.handleControlMessage(socket, attachment, message);
        return;
      }
      await this.handleRelayFrame(socket, attachment, new Uint8Array(message));
    } catch (error) {
      const message = error instanceof HttpError ? error.message : "internal room error";
      this.sendJSON(socket, { type: "error", error: message });
      if (!(error instanceof HttpError)) {
        console.error("websocket message failed", error);
      }
    }
  }

  async webSocketClose(socket: WebSocket): Promise<void> {
    await this.markOffline(socket);
  }

  async webSocketError(socket: WebSocket, error: unknown): Promise<void> {
    console.error("network room websocket error", error);
    await this.markOffline(socket);
    if (socket.readyState === SOCKET_OPEN) {
      socket.close(1011, "websocket error");
    }
  }

  async alarm(): Promise<void> {
    const now = Date.now();
    const nodes = await this.loadNodes();
    for (const node of nodes) {
      if (!node.online || Date.parse(node.expiresAt) > now) {
        continue;
      }
      node.online = false;
      delete node.activeSessionId;
      await this.ctx.storage.put(this.nodeKey(node.publicKey), node);
      for (const socket of this.ctx.getWebSockets(node.publicKey)) {
        socket.close(4000, "lease expired");
      }
      this.broadcast({ type: "peer.offline", public_key: node.publicKey });
    }
    await this.scheduleAlarm();
  }

  private async initialize(request: Request): Promise<Response> {
    if (await this.ctx.storage.get(META_KEY)) {
      throw new HttpError(409, "network already exists");
    }
    const input = await readJson<StoredNetwork>(request);
    if (!/^[0-9a-f-]{36}$/u.test(input.networkId) || !/^[0-9a-f]{64}$/u.test(input.joinTokenHash)) {
      throw new HttpError(400, "network initialization payload is invalid");
    }
    await this.ctx.storage.put(META_KEY, input);
    return json({ network: this.publicMetadata(input) }, 201);
  }

  private async enroll(request: Request): Promise<Response> {
    const meta = await this.requireMeta();
    await this.authorizeToken(request, meta.joinTokenHash, "invalid join token");
    const input = await readJson<Record<string, unknown>>(request);
    const publicKey = normalizePublicKey(input.public_key);
    const nodeName = normalizeNodeName(input.node_name);
    const candidates = normalizeCandidates(input.endpoint_candidates);
    if (await this.ctx.storage.get(this.nodeKey(publicKey))) {
      throw new HttpError(409, "node is already enrolled; revoke it before enrolling again");
    }

    const nodes = await this.loadNodes();
    const address = allocateIPv4(meta.cidr, nodes.map((node) => node.address));
    const deviceToken = randomToken();
    const now = new Date().toISOString();
    const node: NodeRecord = {
      publicKey,
      nodeName,
      address,
      deviceTokenHash: await sha256(deviceToken),
      endpointCandidates: candidates,
      createdAt: now,
      lastSeenAt: now,
      expiresAt: now,
      online: false,
    };
    await this.ctx.storage.put(this.nodeKey(publicKey), node);
    return json(
      {
        network: this.publicMetadata(meta),
        node: this.publicNode(node),
        device_token: deviceToken,
      },
      201,
    );
  }

  private async connectWebSocket(request: Request): Promise<Response> {
    if (request.headers.get("Upgrade")?.toLowerCase() !== "websocket") {
      throw new HttpError(426, "websocket upgrade required");
    }
    const meta = await this.requireMeta();
    const publicKey = normalizePublicKey(new URL(request.url).searchParams.get("public_key"));
    const node = await this.requireNode(publicKey);
    await this.authorizeToken(request, node.deviceTokenHash, "invalid device token");

    for (const existing of this.ctx.getWebSockets(publicKey)) {
      existing.close(4001, "replaced by a newer session");
    }

    const pair = new WebSocketPair();
    const client = pair[0];
    const server = pair[1];
    const session: SessionAttachment = {
      publicKey,
      sessionId: randomToken(12),
      connectedAt: Date.now(),
    };
    server.serializeAttachment(session);
    this.ctx.acceptWebSocket(server, [publicKey]);

    const now = Date.now();
    node.online = true;
    node.activeSessionId = session.sessionId;
    node.lastSeenAt = new Date(now).toISOString();
    node.expiresAt = new Date(now + this.leaseMilliseconds()).toISOString();
    await this.ctx.storage.put(this.nodeKey(publicKey), node);
    await this.scheduleAlarm(Date.parse(node.expiresAt));

    const peers = (await this.loadNodes())
      .filter((candidate) => candidate.publicKey !== publicKey && this.isOnline(candidate))
      .map((candidate) => this.publicNode(candidate));
    this.sendJSON(server, {
      type: "welcome",
      network: this.publicMetadata(meta),
      self: this.publicNode(node),
      peers,
      lease_seconds: this.leaseMilliseconds() / 1000,
      relay: {
        protocol: "netscale-relay-v1",
        header_bytes: 33,
        max_packet_bytes: this.maxRelayPacketBytes(),
      },
    });
    this.broadcast({ type: "peer.upsert", peer: this.publicNode(node) }, server);

    return new Response(null, { status: 101, webSocket: client });
  }

  private async handleControlMessage(
    socket: WebSocket,
    attachment: SessionAttachment,
    raw: string,
  ): Promise<void> {
    if (new TextEncoder().encode(raw).byteLength > MAX_CONTROL_MESSAGE_BYTES) {
      throw new HttpError(413, "control message is too large");
    }
    let message: ControlMessage;
    try {
      message = JSON.parse(raw) as ControlMessage;
    } catch {
      throw new HttpError(400, "control message must be valid JSON");
    }
    if (typeof message.type !== "string") {
      throw new HttpError(400, "control message type is required");
    }

    if (message.type === "heartbeat") {
      const node = await this.touchNode(attachment);
      this.sendJSON(socket, {
        type: "heartbeat.ack",
        server_time: new Date().toISOString(),
        expires_at: node.expiresAt,
      });
      return;
    }
    if (message.type === "candidates.update") {
      const node = await this.touchNode(attachment);
      node.endpointCandidates = normalizeCandidates(message.endpoint_candidates);
      await this.ctx.storage.put(this.nodeKey(node.publicKey), node);
      this.broadcast({ type: "peer.upsert", peer: this.publicNode(node) }, socket);
      this.sendJSON(socket, { type: "candidates.ack" });
      return;
    }
    throw new HttpError(400, `unsupported control message type ${message.type}`);
  }

  private async handleRelayFrame(
    socket: WebSocket,
    attachment: SessionAttachment,
    raw: Uint8Array,
  ): Promise<void> {
    if (this.activeSocket(attachment.publicKey) !== socket) {
      throw new HttpError(409, "websocket session is no longer active");
    }
    await this.touchRelaySession(attachment);
    const frame = decodeRelayFrame(raw, this.maxRelayPacketBytes());
    if (frame.targetPublicKey === attachment.publicKey) {
      throw new HttpError(400, "relay target must identify another node");
    }
    this.consumeRelayBudget(attachment.sessionId, frame.payload.byteLength);
    const target = this.activeSocket(frame.targetPublicKey);
    if (!target) {
      return;
    }
    target.send(encodeRelayFrame(attachment.publicKey, frame.payload));
  }

  private async snapshot(): Promise<Response> {
    const meta = await this.requireMeta();
    const nodes = (await this.loadNodes()).map((node) => this.publicNode(node));
    nodes.sort((left, right) => left.address.localeCompare(right.address));
    return json({
      network: this.publicMetadata(meta),
      nodes,
      active_connections: this.ctx.getWebSockets().filter((socket) => socket.readyState === SOCKET_OPEN).length,
    });
  }

  private async rotateJoinToken(request: Request): Promise<Response> {
    const meta = await this.requireMeta();
    const input = await readJson<{ joinTokenHash?: unknown }>(request);
    if (typeof input.joinTokenHash !== "string" || !/^[0-9a-f]{64}$/u.test(input.joinTokenHash)) {
      throw new HttpError(400, "join token hash is invalid");
    }
    meta.joinTokenHash = input.joinTokenHash;
    meta.updatedAt = new Date().toISOString();
    await this.ctx.storage.put(META_KEY, meta);
    return json({ network: this.publicMetadata(meta) });
  }

  private async revokeNode(publicKey: string): Promise<Response> {
    await this.requireMeta();
    const node = await this.ctx.storage.get<NodeRecord>(this.nodeKey(publicKey));
    if (!node) {
      throw new HttpError(404, "node not found");
    }
    for (const socket of this.ctx.getWebSockets(publicKey)) {
      socket.close(4003, "node revoked");
    }
    await this.ctx.storage.delete(this.nodeKey(publicKey));
    this.broadcast({ type: "peer.removed", public_key: publicKey });
    return json({ status: "ok" });
  }

  private async deleteNetwork(): Promise<Response> {
    await this.requireMeta();
    for (const socket of this.ctx.getWebSockets()) {
      socket.close(4004, "network deleted");
    }
    await this.ctx.storage.deleteAll();
    return json({ status: "ok" });
  }

  private async markOffline(socket: WebSocket): Promise<void> {
    let attachment: SessionAttachment;
    try {
      attachment = this.attachment(socket);
    } catch {
      return;
    }
    this.lastRelayTouches.delete(attachment.sessionId);
    this.relayWindows.delete(attachment.sessionId);
    const node = await this.ctx.storage.get<NodeRecord>(this.nodeKey(attachment.publicKey));
    if (!node || node.activeSessionId !== attachment.sessionId) {
      return;
    }
    node.online = false;
    node.expiresAt = new Date().toISOString();
    delete node.activeSessionId;
    await this.ctx.storage.put(this.nodeKey(node.publicKey), node);
    this.broadcast({ type: "peer.offline", public_key: node.publicKey }, socket);
  }

  private async touchNode(attachment: SessionAttachment): Promise<NodeRecord> {
    const node = await this.requireNode(attachment.publicKey);
    if (!node.online || node.activeSessionId !== attachment.sessionId) {
      throw new HttpError(409, "websocket session is no longer active");
    }
    const now = Date.now();
    node.lastSeenAt = new Date(now).toISOString();
    node.expiresAt = new Date(now + this.leaseMilliseconds()).toISOString();
    await this.ctx.storage.put(this.nodeKey(node.publicKey), node);
    await this.scheduleAlarm(Date.parse(node.expiresAt));
    return node;
  }

  private async scheduleAlarm(candidate?: number): Promise<void> {
    let next = candidate;
    if (next === undefined) {
      const online = (await this.loadNodes()).filter((node) => node.online);
      next = online.reduce<number | undefined>((current, node) => {
        const expiresAt = Date.parse(node.expiresAt);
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

  private async touchRelaySession(attachment: SessionAttachment): Promise<void> {
    const now = Date.now();
    const lastTouch = this.lastRelayTouches.get(attachment.sessionId) ?? 0;
    const touchInterval = Math.max(5_000, Math.floor(this.leaseMilliseconds() / 3));
    if (now - lastTouch < touchInterval) {
      return;
    }
    await this.touchNode(attachment);
    this.lastRelayTouches.set(attachment.sessionId, now);
  }

  private broadcast(message: unknown, excluded?: WebSocket): void {
    for (const socket of this.ctx.getWebSockets()) {
      if (socket !== excluded && socket.readyState === SOCKET_OPEN) {
        this.sendJSON(socket, message);
      }
    }
  }

  private activeSocket(publicKey: string): WebSocket | undefined {
    return this.ctx
      .getWebSockets(publicKey)
      .filter((socket) => socket.readyState === SOCKET_OPEN)
      .sort((left, right) => this.attachment(right).connectedAt - this.attachment(left).connectedAt)[0];
  }

  private sendJSON(socket: WebSocket, message: unknown): void {
    if (socket.readyState === SOCKET_OPEN) {
      socket.send(JSON.stringify(message));
    }
  }

  private attachment(socket: WebSocket): SessionAttachment {
    const value = socket.deserializeAttachment() as SessionAttachment | null;
    if (!value?.publicKey || !value.sessionId || !value.connectedAt) {
      throw new HttpError(400, "websocket session metadata is missing");
    }
    return value;
  }

  private consumeRelayBudget(sessionId: string, bytes: number): void {
    const now = Date.now();
    let window = this.relayWindows.get(sessionId);
    if (!window || now - window.startedAt >= 60_000) {
      window = { startedAt: now, bytes: 0 };
      this.relayWindows.set(sessionId, window);
    }
    window.bytes += bytes;
    if (window.bytes > this.maxRelayBytesPerMinute()) {
      throw new HttpError(429, "relay rate limit exceeded");
    }
  }

  private async authorizeToken(request: Request, expectedHash: string, message: string): Promise<void> {
    const token = bearerToken(request);
    if (!token || !constantTimeEqual(await sha256(token), expectedHash)) {
      throw new HttpError(401, message);
    }
  }

  private async requireMeta(): Promise<StoredNetwork> {
    const meta = await this.ctx.storage.get<StoredNetwork>(META_KEY);
    if (!meta) {
      throw new HttpError(404, "network not found");
    }
    return meta;
  }

  private async requireNode(publicKey: string): Promise<NodeRecord> {
    const node = await this.ctx.storage.get<NodeRecord>(this.nodeKey(publicKey));
    if (!node) {
      throw new HttpError(404, "node is not enrolled");
    }
    return node;
  }

  private async loadNodes(): Promise<NodeRecord[]> {
    const nodes = await this.ctx.storage.list<NodeRecord>({ prefix: NODE_PREFIX });
    return [...nodes.values()];
  }

  private nodeKey(publicKey: string): string {
    return `${NODE_PREFIX}${publicKey}`;
  }

  private publicMetadata(meta: StoredNetwork): NetworkMetadata {
    return {
      networkId: meta.networkId,
      name: meta.name,
      cidr: meta.cidr,
      createdAt: meta.createdAt,
      updatedAt: meta.updatedAt,
    };
  }

  private publicNode(node: NodeRecord): PublicNode {
    const online = this.isOnline(node);
    return {
      public_key: node.publicKey,
      node_name: node.nodeName,
      address: node.address,
      endpoint: node.endpointCandidates[0]?.address ?? "",
      endpoint_candidates: node.endpointCandidates,
      last_seen_at: node.lastSeenAt,
      expires_at: node.expiresAt,
      online,
    };
  }

  private isOnline(node: NodeRecord): boolean {
    return node.online && Date.parse(node.expiresAt) > Date.now();
  }

  private leaseMilliseconds(): number {
    return this.positiveInteger(this.env.LEASE_SECONDS, DEFAULT_LEASE_SECONDS) * 1000;
  }

  private maxRelayPacketBytes(): number {
    return this.positiveInteger(this.env.MAX_RELAY_PACKET_BYTES, DEFAULT_MAX_RELAY_PACKET_BYTES);
  }

  private maxRelayBytesPerMinute(): number {
    return this.positiveInteger(
      this.env.MAX_RELAY_BYTES_PER_MINUTE,
      DEFAULT_MAX_RELAY_BYTES_PER_MINUTE,
    );
  }

  private positiveInteger(value: string | undefined, fallback: number): number {
    const parsed = Number(value);
    return Number.isInteger(parsed) && parsed > 0 ? parsed : fallback;
  }
}
