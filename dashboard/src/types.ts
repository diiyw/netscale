export interface Env {
  ADMIN_TOKEN?: string;
  LEASE_SECONDS?: string;
  MAX_RELAY_PACKET_BYTES?: string;
  MAX_RELAY_BYTES_PER_MINUTE?: string;
  STUN_SERVERS?: string;
  DEFAULT_INTERFACE?: string;
  LISTEN_PORT?: string;
  MTU?: string;
  KEEPALIVE_SECONDS?: string;
  HOST?: string;
  PORT?: string;
  DATA_FILE?: string;
  PUBLIC_URL?: string;
}

export interface NetworkMetadata {
  networkId: string;
  name: string;
  cidr: string;
  createdAt: string;
  updatedAt: string;
}

export interface StoredNetwork extends NetworkMetadata {
  joinTokenHash: string;
}

export interface EndpointCandidate {
  address: string;
  kind?: string;
}

export interface NodeRecord {
  publicKey: string;
  nodeName: string;
  address: string;
  deviceTokenHash: string;
  endpointCandidates: EndpointCandidate[];
  createdAt: string;
  lastSeenAt: string;
  expiresAt: string;
  online: boolean;
  activeSessionId?: string;
}

export interface PublicNode {
  public_key: string;
  node_name: string;
  address: string;
  endpoint: string;
  endpoint_candidates: EndpointCandidate[];
  last_seen_at: string;
  expires_at: string;
  online: boolean;
}

export interface SessionAttachment {
  publicKey: string;
  sessionId: string;
  connectedAt: number;
}

export interface DeviceAuthorizationResult {
  control_url: string;
  websocket_url: string;
  device_token: string;
  network: NetworkMetadata;
  node: PublicNode;
  stun_servers: string[];
  settings: {
    interface_name: string;
    listen_port: number;
    mtu: number;
    persistent_keepalive_seconds: number;
  };
}

export interface PendingDeviceAuthorization {
  deviceCodeHash: string;
  userCode: string;
  publicKey: string;
  nodeName: string;
  createdAt: string;
  expiresAt: string;
  result?: DeviceAuthorizationResult;
}

export interface StoredRoom {
  meta: StoredNetwork;
  nodes: Record<string, NodeRecord>;
}

export interface StoredState {
  version: 1;
  rooms: Record<string, StoredRoom>;
  pendingDevices: Record<string, PendingDeviceAuthorization>;
  userCodes: Record<string, string>;
}
