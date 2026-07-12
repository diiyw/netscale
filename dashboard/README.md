# netscale 控制服务

这是一个可直接自托管的 Node.js HTTP/WebSocket 服务，为 netscale 提供设备授权、网络目录、节点租约、实时 peer 事件和加密 WebSocket 中继。运行状态持久化到本地 JSON 文件，不依赖 Cloudflare、Wrangler 或外部数据库。

## Docker Compose 部署

```bash
cp .env.example .env
```

编辑 `.env`：

```dotenv
ADMIN_TOKEN=生成一个足够长的随机管理令牌
PUBLIC_URL=https://control.example.com
```

然后启动：

```bash
docker compose up -d --build
curl http://127.0.0.1:8787/v1/health
```

数据保存在 Compose 的 `netscale-data` volume。升级服务时不要删除这个 volume。

### Caddy 示例

```caddyfile
control.example.com {
    reverse_proxy 127.0.0.1:8787
}
```

### Nginx 示例

```nginx
location / {
    proxy_pass http://127.0.0.1:8787;
    proxy_http_version 1.1;
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
}
```

`PUBLIC_URL` 用来生成客户端收到的 HTTPS/WSS 地址。若反向代理正确传递 `X-Forwarded-Host` 和 `X-Forwarded-Proto`，它可以省略，但生产环境建议显式设置。

## 直接运行

需要 Node.js 22 或更高版本：

```bash
npm install
npm run check
npm test
npm run build
ADMIN_TOKEN='replace-me' PUBLIC_URL='http://127.0.0.1:8787' npm start
```

开发模式：

```bash
ADMIN_TOKEN='replace-me' npm run dev
```

默认监听 `0.0.0.0:8787`，默认数据文件为 `./data/netscale.json`。

## 配置

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `ADMIN_TOKEN` | 无 | 管理 API 的 Bearer token，生产环境必须设置 |
| `HOST` | `0.0.0.0` | 监听地址 |
| `PORT` | `8787` | 监听端口 |
| `DATA_FILE` | `./data/netscale.json` | 持久化文件路径 |
| `PUBLIC_URL` | 自动推断 | 外部访问地址，例如 `https://control.example.com` |
| `STUN_SERVERS` | `stun.l.google.com:19302` | 逗号分隔的 STUN 地址 |
| `DEFAULT_INTERFACE` | `netscale0` | 客户端 WireGuard 接口名 |
| `LISTEN_PORT` | `51820` | 客户端 WireGuard 监听端口 |
| `MTU` | `1420` | 客户端接口 MTU |
| `KEEPALIVE_SECONDS` | `25` | WireGuard persistent keepalive |
| `LEASE_SECONDS` | `90` | 在线节点租约 |
| `MAX_RELAY_PACKET_BYTES` | `65535` | 单个中继包上限 |
| `MAX_RELAY_BYTES_PER_MINUTE` | `67108864` | 每个连接每分钟中继流量上限 |

服务使用临时文件加原子重命名写入数据。它适合单实例部署；不要让多个服务实例同时读写同一个 `DATA_FILE`。备份时复制该文件或 Docker volume 即可。

## 创建和管理网络

管理员 API 使用 `Authorization: Bearer <ADMIN_TOKEN>`：

```bash
curl -X POST https://control.example.com/v1/admin/networks \
  -H 'Authorization: Bearer ADMIN_TOKEN' \
  -H 'Content-Type: application/json' \
  -d '{"name":"demo","cidr":"10.88.0.0/24"}'
```

响应中的 `invite_code` 只展示一次，格式为 `networkId.joinToken`。

```text
GET    /v1/admin/networks
GET    /v1/admin/networks/:network_id
DELETE /v1/admin/networks/:network_id
POST   /v1/admin/networks/:network_id/rotate-join-token
DELETE /v1/admin/networks/:network_id/nodes/:public_key
```

## 协议

设备码授权、控制 WebSocket 和二进制中继协议保持原有接口：

```text
wss://control.example.com/v1/networks/:network_id/connect?public_key=:public_key
Authorization: Bearer <device_token>
```

连接后服务发送 `welcome`，随后推送 `peer.upsert`、`peer.offline` 和 `peer.removed`。客户端发送 `heartbeat` 和 `candidates.update`。

二进制中继帧格式：

```text
byte 0       协议版本 1
bytes 1..32  目标 WireGuard 公钥
bytes 33..   WireGuard 加密包
```

转发时服务将公钥字段替换为来源节点公钥。不同网络拥有独立房间，数据不会跨网络转发。WireGuard 私钥始终只存在客户端；持久化的入网令牌和设备令牌均为 SHA-256 摘要。
