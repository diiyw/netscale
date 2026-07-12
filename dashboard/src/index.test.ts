import { mkdtemp, rm } from "node:fs/promises";
import { join } from "node:path";
import { tmpdir } from "node:os";

import { describe, expect, it } from "vitest";

import { createApplication } from "./index";
import { JsonStore } from "./store";

describe("self-hosted control service", () => {
  it("persists a complete device authorization flow", async () => {
    const directory = await mkdtemp(join(tmpdir(), "netscale-test-"));
    const dataFile = join(directory, "netscale.json");
    try {
      const store = new JsonStore(dataFile);
      await store.load();
      const app = createApplication(
        { ADMIN_TOKEN: "test-admin", STUN_SERVERS: "stun.example.com:3478" },
        store,
      );
      const created = await app.fetch(
        request("/v1/admin/networks", {
          method: "POST",
          headers: adminHeaders(),
          body: JSON.stringify({ name: "test", cidr: "10.88.0.0/29" }),
        }),
      );
      expect(created.status).toBe(201);
      const network = (await created.json()) as { invite_code: string; network: { networkId: string } };

      const started = await app.fetch(
        request("/v1/device/start", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ node_name: "node-a", public_key: "11".repeat(32) }),
        }),
      );
      const device = (await started.json()) as { device_code: string; user_code: string };

      const approved = await app.fetch(
        request("/v1/device/authorize", {
          method: "POST",
          headers: { "Content-Type": "application/x-www-form-urlencoded" },
          body: new URLSearchParams({ user_code: device.user_code, invite_code: network.invite_code }),
        }),
      );
      expect(approved.status).toBe(200);

      const token = await app.fetch(
        request("/v1/device/token", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ device_code: device.device_code }),
        }),
      );
      expect(token.status).toBe(200);
      await expect(token.json()).resolves.toMatchObject({
        control_url: "https://control.example.com",
        websocket_url: `wss://control.example.com/v1/networks/${network.network.networkId}/connect`,
        node: { address: "10.88.0.1/32" },
        stun_servers: ["stun.example.com:3478"],
      });

      const reloaded = new JsonStore(dataFile);
      await reloaded.load();
      expect(reloaded.listNetworks()).toHaveLength(1);
      expect(reloaded.listNodes(network.network.networkId)).toHaveLength(1);
    } finally {
      await rm(directory, { recursive: true, force: true });
    }
  });
});

function request(path: string, init?: RequestInit): Request {
  return new Request(`https://control.example.com${path}`, init);
}

function adminHeaders(): HeadersInit {
  return { Authorization: "Bearer test-admin", "Content-Type": "application/json" };
}
