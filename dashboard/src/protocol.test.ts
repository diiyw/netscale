import { describe, expect, it } from "vitest";

import {
  decodeRelayFrame,
  encodeRelayFrame,
  normalizeCandidates,
  normalizePublicKey,
  RELAY_HEADER_BYTES,
} from "./protocol";

const PUBLIC_KEY_A = "11".repeat(32);

describe("control protocol validation", () => {
  it("normalizes WireGuard public keys", () => {
    expect(normalizePublicKey(PUBLIC_KEY_A.toUpperCase())).toBe(PUBLIC_KEY_A);
  });

  it("rejects an all-zero public key", () => {
    expect(() => normalizePublicKey("00".repeat(32))).toThrow("non-zero");
  });

  it("deduplicates endpoint candidates without changing priority", () => {
    expect(
      normalizeCandidates([
        { address: "203.0.113.10:51820", kind: "stun" },
        { address: "203.0.113.10:51820", kind: "observed" },
        { address: "[2001:db8::1]:51820", kind: "host" },
      ]),
    ).toEqual([
      { address: "203.0.113.10:51820", kind: "stun" },
      { address: "[2001:db8::1]:51820", kind: "host" },
    ]);
  });
});

describe("relay frames", () => {
  it("encodes the sender and preserves an encrypted payload", () => {
    const payload = new Uint8Array([1, 2, 3, 4]);
    const encoded = encodeRelayFrame(PUBLIC_KEY_A, payload);
    const decoded = decodeRelayFrame(encoded, 1024);

    expect(encoded.byteLength).toBe(RELAY_HEADER_BYTES + payload.byteLength);
    expect(decoded.targetPublicKey).toBe(PUBLIC_KEY_A);
    expect([...decoded.payload]).toEqual([...payload]);
  });

  it("rejects oversized payloads", () => {
    const encoded = encodeRelayFrame(PUBLIC_KEY_A, new Uint8Array([1, 2]));
    expect(() => decodeRelayFrame(encoded, 1)).toThrow("payload size");
  });

  it("rejects unknown protocol versions", () => {
    const encoded = encodeRelayFrame(PUBLIC_KEY_A, new Uint8Array([1]));
    encoded[0] = 2;
    expect(() => decodeRelayFrame(encoded, 1024)).toThrow("invalid relay frame");
  });
});
