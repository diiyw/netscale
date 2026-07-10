import { HttpError } from "./http";

export interface IPv4Network {
  cidr: string;
  network: number;
  broadcast: number;
  prefix: number;
}

export function parseIPv4Cidr(input: string): IPv4Network {
  const [rawAddress, rawPrefix, ...rest] = input.trim().split("/");
  if (!rawAddress || !rawPrefix || rest.length > 0) {
    throw new HttpError(400, "cidr must be a valid IPv4 CIDR");
  }
  const address = parseIPv4(rawAddress);
  const prefix = Number(rawPrefix);
  if (!Number.isInteger(prefix) || prefix < 0 || prefix > 30) {
    throw new HttpError(400, "cidr prefix must be between 0 and 30");
  }

  const blockSize = 2 ** (32 - prefix);
  const network = Math.floor(address / blockSize) * blockSize;
  const broadcast = network + blockSize - 1;
  return {
    cidr: `${formatIPv4(network)}/${prefix}`,
    network,
    broadcast,
    prefix,
  };
}

export function parseIPv4(input: string): number {
  const parts = input.split(".");
  if (parts.length !== 4) {
    throw new HttpError(400, `invalid IPv4 address ${input}`);
  }
  let value = 0;
  for (const part of parts) {
    if (!/^\d{1,3}$/u.test(part)) {
      throw new HttpError(400, `invalid IPv4 address ${input}`);
    }
    const octet = Number(part);
    if (octet > 255) {
      throw new HttpError(400, `invalid IPv4 address ${input}`);
    }
    value = value * 256 + octet;
  }
  return value;
}

export function formatIPv4(value: number): string {
  if (!Number.isInteger(value) || value < 0 || value > 0xffff_ffff) {
    throw new Error("IPv4 value is out of range");
  }
  return [24, 16, 8, 0].map((shift) => Math.floor(value / 2 ** shift) % 256).join(".");
}

export function allocateIPv4(cidr: string, assignedAddresses: Iterable<string>): string {
  const network = parseIPv4Cidr(cidr);
  const used = new Set<number>();
  for (const assigned of assignedAddresses) {
    const address = assigned.split("/", 1)[0];
    if (address) {
      used.add(parseIPv4(address));
    }
  }

  for (let candidate = network.network + 1; candidate < network.broadcast; candidate += 1) {
    if (!used.has(candidate)) {
      return `${formatIPv4(candidate)}/32`;
    }
  }
  throw new HttpError(409, `network ${network.cidr} has no available addresses`);
}
