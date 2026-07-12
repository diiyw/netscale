import { mkdir, readFile, rename, writeFile } from "node:fs/promises";
import { dirname } from "node:path";

import type { NetworkMetadata, NodeRecord, PendingDeviceAuthorization, StoredNetwork, StoredState } from "./types";

const EMPTY_STATE: StoredState = {
  version: 1,
  rooms: {},
  pendingDevices: {},
  userCodes: {},
};

export class JsonStore {
  private state: StoredState = structuredClone(EMPTY_STATE);
  private writeQueue: Promise<void> = Promise.resolve();

  constructor(private readonly filePath: string) {}

  async load(): Promise<void> {
    try {
      const parsed = JSON.parse(await readFile(this.filePath, "utf8")) as StoredState;
      if (parsed.version !== 1 || !parsed.rooms || !parsed.pendingDevices || !parsed.userCodes) {
        throw new Error("unsupported data file format");
      }
      this.state = parsed;
      this.markAllNodesOffline();
      await this.save();
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== "ENOENT") {
        throw error;
      }
      await this.save();
    }
  }

  listNetworks(): NetworkMetadata[] {
    return Object.values(this.state.rooms)
      .map(({ meta }) => publicMetadata(meta))
      .sort((left, right) => left.createdAt.localeCompare(right.createdAt));
  }

  getNetwork(networkId: string): StoredNetwork | undefined {
    return this.state.rooms[networkId]?.meta;
  }

  async createNetwork(network: StoredNetwork): Promise<void> {
    if (this.state.rooms[network.networkId]) {
      throw new Error("network already exists");
    }
    this.state.rooms[network.networkId] = { meta: network, nodes: {} };
    await this.save();
  }

  async updateNetwork(network: StoredNetwork): Promise<void> {
    const room = this.state.rooms[network.networkId];
    if (!room) {
      throw new Error("network not found");
    }
    room.meta = network;
    await this.save();
  }

  async deleteNetwork(networkId: string): Promise<void> {
    delete this.state.rooms[networkId];
    await this.save();
  }

  listNodes(networkId: string): NodeRecord[] {
    return Object.values(this.state.rooms[networkId]?.nodes ?? {});
  }

  getNode(networkId: string, publicKey: string): NodeRecord | undefined {
    return this.state.rooms[networkId]?.nodes[publicKey];
  }

  async putNode(networkId: string, node: NodeRecord): Promise<void> {
    const room = this.state.rooms[networkId];
    if (!room) {
      throw new Error("network not found");
    }
    room.nodes[node.publicKey] = node;
    await this.save();
  }

  async deleteNode(networkId: string, publicKey: string): Promise<void> {
    const room = this.state.rooms[networkId];
    if (room) {
      delete room.nodes[publicKey];
      await this.save();
    }
  }

  getPending(deviceCodeHash: string): PendingDeviceAuthorization | undefined {
    return this.state.pendingDevices[deviceCodeHash];
  }

  getDeviceHashByUserCode(userCode: string): string | undefined {
    return this.state.userCodes[userCode];
  }

  async putPending(pending: PendingDeviceAuthorization): Promise<void> {
    this.state.pendingDevices[pending.deviceCodeHash] = pending;
    this.state.userCodes[pending.userCode] = pending.deviceCodeHash;
    await this.save();
  }

  async deletePending(deviceCodeHash: string, userCode: string): Promise<void> {
    delete this.state.pendingDevices[deviceCodeHash];
    delete this.state.userCodes[userCode];
    await this.save();
  }

  async cleanupExpiredPending(now = Date.now()): Promise<void> {
    let changed = false;
    for (const [hash, pending] of Object.entries(this.state.pendingDevices)) {
      if (Date.parse(pending.expiresAt) <= now) {
        delete this.state.pendingDevices[hash];
        delete this.state.userCodes[pending.userCode];
        changed = true;
      }
    }
    if (changed) {
      await this.save();
    }
  }

  private markAllNodesOffline(): void {
    const now = new Date().toISOString();
    for (const room of Object.values(this.state.rooms)) {
      for (const node of Object.values(room.nodes)) {
        node.online = false;
        node.expiresAt = now;
        delete node.activeSessionId;
      }
    }
  }

  private save(): Promise<void> {
    const snapshot = JSON.stringify(this.state, null, 2);
    this.writeQueue = this.writeQueue.then(async () => {
      await mkdir(dirname(this.filePath), { recursive: true });
      const temporary = `${this.filePath}.tmp`;
      await writeFile(temporary, `${snapshot}\n`, { mode: 0o600 });
      await rename(temporary, this.filePath);
    });
    return this.writeQueue;
  }
}

export function publicMetadata(network: StoredNetwork): NetworkMetadata {
  return {
    networkId: network.networkId,
    name: network.name,
    cidr: network.cidr,
    createdAt: network.createdAt,
    updatedAt: network.updatedAt,
  };
}
