import { bytesToHex, hexToBytes } from "./crypto";
import { HttpError } from "./http";
import type { EndpointCandidate } from "./types";

export const RELAY_PROTOCOL_VERSION = 1;
export const RELAY_HEADER_BYTES = 33;
export const MAX_CONTROL_MESSAGE_BYTES = 64 * 1024;

export function normalizePublicKey(value: unknown): string {
  if (typeof value !== "string") {
    throw new HttpError(400, "public_key is required");
  }
  const normalized = value.trim().toLowerCase();
  if (!/^[0-9a-f]{64}$/u.test(normalized) || /^0+$/u.test(normalized)) {
    throw new HttpError(400, "public_key must be a non-zero 32-byte hex key");
  }
  return normalized;
}

export function normalizeNodeName(value: unknown): string {
  if (typeof value !== "string") {
    throw new HttpError(400, "node_name is required");
  }
  const normalized = value.trim();
  if (normalized.length === 0 || normalized.length > 128) {
    throw new HttpError(400, "node_name must contain between 1 and 128 characters");
  }
  return normalized;
}

export function normalizeCandidates(value: unknown): EndpointCandidate[] {
  if (value === undefined || value === null) {
    return [];
  }
  if (!Array.isArray(value) || value.length > 32) {
    throw new HttpError(400, "endpoint_candidates must contain at most 32 values");
  }

  const seen = new Set<string>();
  const result: EndpointCandidate[] = [];
  for (const item of value) {
    if (!item || typeof item !== "object") {
      throw new HttpError(400, "endpoint candidate must be an object");
    }
    const candidate = item as Record<string, unknown>;
    const address = typeof candidate.address === "string" ? candidate.address.trim() : "";
    const kind = typeof candidate.kind === "string" ? candidate.kind.trim() : "";
    if (!isAddrPort(address)) {
      throw new HttpError(400, `invalid endpoint candidate ${address || "<empty>"}`);
    }
    if (kind.length > 32) {
      throw new HttpError(400, "endpoint candidate kind is too long");
    }
    if (seen.has(address)) {
      continue;
    }
    seen.add(address);
    result.push(kind ? { address, kind } : { address });
  }
  return result;
}

export function decodeRelayFrame(frame: Uint8Array, maxPayloadBytes: number): {
  targetPublicKey: string;
  payload: Uint8Array;
} {
  if (frame.byteLength < RELAY_HEADER_BYTES || frame[0] !== RELAY_PROTOCOL_VERSION) {
    throw new HttpError(400, "invalid relay frame");
  }
  const payload = frame.subarray(RELAY_HEADER_BYTES);
  if (payload.byteLength === 0 || payload.byteLength > maxPayloadBytes) {
    throw new HttpError(413, "relay payload size is invalid");
  }
  return {
    targetPublicKey: bytesToHex(frame.subarray(1, RELAY_HEADER_BYTES)),
    payload,
  };
}

export function encodeRelayFrame(sourcePublicKey: string, payload: Uint8Array): Uint8Array {
  const source = hexToBytes(sourcePublicKey);
  if (!source || source.byteLength !== 32) {
    throw new Error("source public key is invalid");
  }
  const result = new Uint8Array(RELAY_HEADER_BYTES + payload.byteLength);
  result[0] = RELAY_PROTOCOL_VERSION;
  result.set(source, 1);
  result.set(payload, RELAY_HEADER_BYTES);
  return result;
}

function isAddrPort(value: string): boolean {
  const ipv4 = /^(\d{1,3}(?:\.\d{1,3}){3}):(\d{1,5})$/u.exec(value);
  if (ipv4) {
    const octets = ipv4[1]?.split(".").map(Number) ?? [];
    return octets.length === 4 && octets.every((part) => part >= 0 && part <= 255) && validPort(ipv4[2]);
  }
  const ipv6 = /^\[([0-9a-f:.]+)\]:(\d{1,5})$/iu.exec(value);
  return Boolean(ipv6?.[1]?.includes(":") && validPort(ipv6[2]));
}

function validPort(value: string | undefined): boolean {
  const port = Number(value);
  return Number.isInteger(port) && port > 0 && port <= 65535;
}
