import type WebSocket from "ws";

import { constantTimeEqual, randomToken, sha256 } from "./crypto";
import { bearerToken, errorResponse, HttpError, json, readJson } from "./http";
import { allocateIPv4 } from "./ip";
import {
  decodeRelayFrame,
  encodeRelayFrame,
  MAX_CONTROL_MESSAGE_BYTES,
  normalizeCandidates,
  normalizeNodeName,
  normalizePublicKey,
} from "./protocol";
import { JsonStore, publicMetadata } from "./store";
import type { Env, NetworkMetadata, NodeRecord, PublicNode, SessionAttachment, StoredNetwork } from "./types";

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

export interface PreparedConnection {
  meta: StoredNetwork;
  node: NodeRecord;
  session: SessionAttachment;
  peers: PublicNode[];
}

export class NetworkRoom {
  private readonly relayWindows = new Map<string, RelayWindow>();
  private readonly lastRelayTouches = new Map<string, number>();
  private readonly sockets = new Map<string, WebSocket>();
  private readonly attachments = new WeakMap<WebSocket, SessionAttachment>();

  constructor(
    private readonly networkId: string,
    private readonly store: JsonStore,
    private readonly env: Env,
  ) {}

  async fetch(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
    const request = input instanceof Request && init === undefined ? input : new Request(input, init);
    try {
      const url = new URL(request.url);
      if (url.pathname === "/internal/initialize" && request.method === "POST") {
        return this.initialize(request);
      }
      if (url.pathname === "/internal/enroll" && request.method === "POST") {
        return this.enroll(request);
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

  async prepareConnection(request: Request): Promise<PreparedConnection> {
    const meta = this.requireMeta();
    const publicKey = normalizePublicKey(new URL(request.url).searchParams.get("public_key"));
    const node = this.requireNode(publicKey);
    await this.authorizeToken(request, node.deviceTokenHash, "invalid device token");
    return {
      meta,
      node,
      session: { publicKey, sessionId: randomToken(12), connectedAt: Date.now() },
      peers: this.store
        .listNodes(this.networkId)
        .filter((candidate) => candidate.publicKey !== publicKey && this.isOnline(candidate))
        .map((candidate) => this.publicNode(candidate)),
    };
  }

  async acceptConnection(socket: WebSocket, prepared: PreparedConnection): Promise<void> {
    const existing = this.sockets.get(prepared.session.publicKey);
    if (existing?.readyState === SOCKET_OPEN) {
      existing.close(4001, "replaced by a newer session");
    }
    this.sockets.set(prepared.session.publicKey, socket);
    this.attachments.set(socket, prepared.session);

    const now = Date.now();
    const node = this.requireNode(prepared.session.publicKey);
    node.online = true;
    node.activeSessionId = prepared.session.sessionId;
    node.lastSeenAt = new Date(now).toISOString();
    node.expiresAt = new Date(now + this.leaseMilliseconds()).toISOString();
    await this.store.putNode(this.networkId, node);

    socket.on("message", (data, isBinary) => {
      const message = isBinary ? new Uint8Array(data as Buffer) : data.toString();
      void this.webSocketMessage(socket, message);
    });
    socket.on("close", () => void this.markOffline(socket));
    socket.on("error", (error) => {
      console.error("network room websocket error", error);
      void this.markOffline(socket);
    });

    this.sendJSON(socket, {
      type: "welcome",
      network: publicMetadata(prepared.meta),
      self: this.publicNode(node),
      peers: prepared.peers,
      lease_seconds: this.leaseMilliseconds() / 1000,
      relay: {
        protocol: "netscale-relay-v1",
        header_bytes: 33,
        max_packet_bytes: this.maxRelayPacketBytes(),
      },
    });
    this.broadcast({ type: "peer.upsert", peer: this.publicNode(node) }, socket);
  }

  async sweepExpired(now = Date.now()): Promise<void> {
    for (const node of this.store.listNodes(this.networkId)) {
      if (!node.online || Date.parse(node.expiresAt) > now) {
        continue;
      }
      node.online = false;
      delete node.activeSessionId;
      await this.store.putNode(this.networkId, node);
      this.sockets.get(node.publicKey)?.close(4000, "lease expired");
      this.broadcast({ type: "peer.offline", public_key: node.publicKey });
    }
  }

  private async initialize(request: Request): Promise<Response> {
    if (this.store.getNetwork(this.networkId)) {
      throw new HttpError(409, "network already exists");
    }
    const input = await readJson<StoredNetwork>(request);
    if (input.networkId !== this.networkId || !/^[0-9a-f-]{36}$/u.test(input.networkId) || !/^[0-9a-f]{64}$/u.test(input.joinTokenHash)) {
      throw new HttpError(400, "network initialization payload is invalid");
    }
    await this.store.createNetwork(input);
    return json({ network: publicMetadata(input) }, 201);
  }

  private async enroll(request: Request): Promise<Response> {
    const meta = this.requireMeta();
    await this.authorizeToken(request, meta.joinTokenHash, "invalid join token");
    const input = await readJson<Record<string, unknown>>(request);
    const publicKey = normalizePublicKey(input.public_key);
    const nodeName = normalizeNodeName(input.node_name);
    const candidates = normalizeCandidates(input.endpoint_candidates);
    if (this.store.getNode(this.networkId, publicKey)) {
      throw new HttpError(409, "node is already enrolled; revoke it before enrolling again");
    }

    const nodes = this.store.listNodes(this.networkId);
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
    await this.store.putNode(this.networkId, node);
    return json({ network: publicMetadata(meta), node: this.publicNode(node), device_token: deviceToken }, 201);
  }

  private async webSocketMessage(socket: WebSocket, message: string | Uint8Array): Promise<void> {
    try {
      const attachment = this.attachment(socket);
      if (typeof message === "string") {
        await this.handleControlMessage(socket, attachment, message);
      } else {
        await this.handleRelayFrame(socket, attachment, message);
      }
    } catch (error) {
      const message = error instanceof HttpError ? error.message : "internal room error";
      this.sendJSON(socket, { type: "error", error: message });
      if (!(error instanceof HttpError)) {
        console.error("websocket message failed", error);
      }
    }
  }

  private async handleControlMessage(socket: WebSocket, attachment: SessionAttachment, raw: string): Promise<void> {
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
      this.sendJSON(socket, { type: "heartbeat.ack", server_time: new Date().toISOString(), expires_at: node.expiresAt });
      return;
    }
    if (message.type === "candidates.update") {
      const node = await this.touchNode(attachment);
      node.endpointCandidates = normalizeCandidates(message.endpoint_candidates);
      await this.store.putNode(this.networkId, node);
      this.broadcast({ type: "peer.upsert", peer: this.publicNode(node) }, socket);
      this.sendJSON(socket, { type: "candidates.ack" });
      return;
    }
    throw new HttpError(400, `unsupported control message type ${message.type}`);
  }

  private async handleRelayFrame(socket: WebSocket, attachment: SessionAttachment, raw: Uint8Array): Promise<void> {
    if (this.activeSocket(attachment.publicKey) !== socket) {
      throw new HttpError(409, "websocket session is no longer active");
    }
    await this.touchRelaySession(attachment);
    const frame = decodeRelayFrame(raw, this.maxRelayPacketBytes());
    if (frame.targetPublicKey === attachment.publicKey) {
      throw new HttpError(400, "relay target must identify another node");
    }
    this.consumeRelayBudget(attachment.sessionId, frame.payload.byteLength);
    this.activeSocket(frame.targetPublicKey)?.send(encodeRelayFrame(attachment.publicKey, frame.payload));
  }

  private snapshot(): Response {
    const meta = this.requireMeta();
    const nodes = this.store.listNodes(this.networkId).map((node) => this.publicNode(node));
    nodes.sort((left, right) => left.address.localeCompare(right.address));
    return json({
      network: publicMetadata(meta),
      nodes,
      active_connections: [...this.sockets.values()].filter((socket) => socket.readyState === SOCKET_OPEN).length,
    });
  }

  private async rotateJoinToken(request: Request): Promise<Response> {
    const meta = this.requireMeta();
    const input = await readJson<{ joinTokenHash?: unknown }>(request);
    if (typeof input.joinTokenHash !== "string" || !/^[0-9a-f]{64}$/u.test(input.joinTokenHash)) {
      throw new HttpError(400, "join token hash is invalid");
    }
    meta.joinTokenHash = input.joinTokenHash;
    meta.updatedAt = new Date().toISOString();
    await this.store.updateNetwork(meta);
    return json({ network: publicMetadata(meta) });
  }

  private async revokeNode(publicKey: string): Promise<Response> {
    this.requireMeta();
    if (!this.store.getNode(this.networkId, publicKey)) {
      throw new HttpError(404, "node not found");
    }
    this.sockets.get(publicKey)?.close(4003, "node revoked");
    this.sockets.delete(publicKey);
    await this.store.deleteNode(this.networkId, publicKey);
    this.broadcast({ type: "peer.removed", public_key: publicKey });
    return json({ status: "ok" });
  }

  private async deleteNetwork(): Promise<Response> {
    this.requireMeta();
    for (const socket of this.sockets.values()) {
      socket.close(4004, "network deleted");
    }
    this.sockets.clear();
    await this.store.deleteNetwork(this.networkId);
    return json({ status: "ok" });
  }

  private async markOffline(socket: WebSocket): Promise<void> {
    const attachment = this.attachments.get(socket);
    if (!attachment) {
      return;
    }
    this.lastRelayTouches.delete(attachment.sessionId);
    this.relayWindows.delete(attachment.sessionId);
    if (this.sockets.get(attachment.publicKey) === socket) {
      this.sockets.delete(attachment.publicKey);
    }
    const node = this.store.getNode(this.networkId, attachment.publicKey);
    if (!node || node.activeSessionId !== attachment.sessionId) {
      return;
    }
    node.online = false;
    node.expiresAt = new Date().toISOString();
    delete node.activeSessionId;
    await this.store.putNode(this.networkId, node);
    this.broadcast({ type: "peer.offline", public_key: node.publicKey }, socket);
  }

  private async touchNode(attachment: SessionAttachment): Promise<NodeRecord> {
    const node = this.requireNode(attachment.publicKey);
    if (!node.online || node.activeSessionId !== attachment.sessionId) {
      throw new HttpError(409, "websocket session is no longer active");
    }
    const now = Date.now();
    node.lastSeenAt = new Date(now).toISOString();
    node.expiresAt = new Date(now + this.leaseMilliseconds()).toISOString();
    await this.store.putNode(this.networkId, node);
    return node;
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
    for (const socket of this.sockets.values()) {
      if (socket !== excluded) {
        this.sendJSON(socket, message);
      }
    }
  }

  private activeSocket(publicKey: string): WebSocket | undefined {
    const socket = this.sockets.get(publicKey);
    return socket?.readyState === SOCKET_OPEN ? socket : undefined;
  }

  private sendJSON(socket: WebSocket, message: unknown): void {
    if (socket.readyState === SOCKET_OPEN) {
      socket.send(JSON.stringify(message));
    }
  }

  private attachment(socket: WebSocket): SessionAttachment {
    const value = this.attachments.get(socket);
    if (!value) {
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

  private requireMeta(): StoredNetwork {
    const meta = this.store.getNetwork(this.networkId);
    if (!meta) {
      throw new HttpError(404, "network not found");
    }
    return meta;
  }

  private requireNode(publicKey: string): NodeRecord {
    const node = this.store.getNode(this.networkId, publicKey);
    if (!node) {
      throw new HttpError(404, "node is not enrolled");
    }
    return node;
  }

  private isOnline(node: NodeRecord): boolean {
    return node.online && Date.parse(node.expiresAt) > Date.now();
  }

  private publicNode(node: NodeRecord): PublicNode {
    const candidates = node.endpointCandidates ?? [];
    return {
      public_key: node.publicKey,
      node_name: node.nodeName,
      address: node.address,
      endpoint: candidates[0]?.address ?? "",
      endpoint_candidates: candidates,
      last_seen_at: node.lastSeenAt,
      expires_at: node.expiresAt,
      online: this.isOnline(node),
    };
  }

  private leaseMilliseconds(): number {
    return this.positiveInteger(this.env.LEASE_SECONDS, DEFAULT_LEASE_SECONDS) * 1000;
  }

  private maxRelayPacketBytes(): number {
    return this.positiveInteger(this.env.MAX_RELAY_PACKET_BYTES, DEFAULT_MAX_RELAY_PACKET_BYTES);
  }

  private maxRelayBytesPerMinute(): number {
    return this.positiveInteger(this.env.MAX_RELAY_BYTES_PER_MINUTE, DEFAULT_MAX_RELAY_BYTES_PER_MINUTE);
  }

  private positiveInteger(value: string | undefined, fallback: number): number {
    const parsed = Number(value);
    return Number.isInteger(parsed) && parsed > 0 ? parsed : fallback;
  }
}

export class RoomRegistry {
  private readonly rooms = new Map<string, NetworkRoom>();

  constructor(
    private readonly store: JsonStore,
    private readonly env: Env,
  ) {}

  get(networkId: string): NetworkRoom {
    let room = this.rooms.get(networkId);
    if (!room) {
      room = new NetworkRoom(networkId, this.store, this.env);
      this.rooms.set(networkId, room);
    }
    return room;
  }

  async sweepExpired(): Promise<void> {
    await Promise.all([...this.rooms.values()].map((room) => room.sweepExpired()));
  }
}
