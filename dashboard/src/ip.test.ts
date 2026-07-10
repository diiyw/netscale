import { describe, expect, it } from "vitest";

import { allocateIPv4, formatIPv4, parseIPv4, parseIPv4Cidr } from "./ip";

describe("IPv4 network helpers", () => {
  it("normalizes a CIDR to its network address", () => {
    expect(parseIPv4Cidr("10.88.0.42/24").cidr).toBe("10.88.0.0/24");
  });

  it("allocates the first usable unassigned address", () => {
    expect(allocateIPv4("10.88.0.0/29", ["10.88.0.1/32", "10.88.0.3/32"])).toBe("10.88.0.2/32");
  });

  it("round trips the full unsigned IPv4 range", () => {
    expect(formatIPv4(parseIPv4("255.255.255.255"))).toBe("255.255.255.255");
  });

  it("rejects CIDRs without usable host addresses", () => {
    expect(() => parseIPv4Cidr("10.0.0.0/31")).toThrow("between 0 and 30");
  });

  it("reports a full network", () => {
    expect(() => allocateIPv4("192.0.2.0/30", ["192.0.2.1/32", "192.0.2.2/32"])).toThrow(
      "has no available addresses",
    );
  });
});
