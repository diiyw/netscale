# netscale Worker

Cloudflare Worker 和 Durable Objects 为 netscale 提供设备授权、网络目录、节点租约、实时 peer 事件和加密 WebSocket 中继。

## 部署

```bash
npm install
npx wrangler secret put ADMIN_TOKEN
npm run check
npm test
npm run deploy
```

本地开发：

```bash
cp .dev.vars.example .dev.vars
npm run dev
```

本地 Worker 默认监听 `http://127.0.0.1:8787`，与源码构建的客户端默认地址一致。

## 创建网络

管理员 API 使用 `Authorization: Bearer <ADMIN_TOKEN>`。

```bash
curl -X POST https://control.example.com/v1/admin/networks \
  -H 'Authorization: Bearer ADMIN_TOKEN' \
  -H 'Content-Type: application/json' \
  -d '{"name":"demo","cidr":"10.88.0.0/24"}'
```

响应中的 `invite_code` 只展示一次，格式为：

```text
networkId.joinToken
```

其它管理路由：

```text
GET    /v1/admin/networks
GET    /v1/admin/networks/:network_id
DELETE /v1/admin/networks/:network_id
POST   /v1/admin/networks/:network_id/rotate-join-token
DELETE /v1/admin/networks/:network_id/nodes/:public_key
```

## 设备码授权

CLI 首先创建短期设备请求：

```http
POST /v1/device/start
Content-Type: application/json

{"node_name":"node-a","public_key":"..."}
```

Worker 返回 `device_code`、`user_code` 和 `verification_uri_complete`。CLI 打开授权页，用户粘贴网络邀请码并批准。CLI 随后轮询：

```http
POST /v1/device/token
Content-Type: application/json

{"device_code":"..."}
```

批准后返回完整客户端配置：设备令牌、网络和节点信息、WebSocket URL、STUN 服务与 WireGuard 运行参数。设备令牌被 CLI 领取后，待授权记录立即删除。

WireGuard 私钥始终只存在客户端。Worker 持久化的入网令牌和设备令牌均为 SHA-256 摘要。

## 控制 WebSocket

```text
wss://control.example.com/v1/networks/:network_id/connect?public_key=:public_key
Authorization: Bearer <device_token>
```

连接后发送 `welcome`，随后推送：

```text
peer.upsert
peer.offline
peer.removed
```

客户端发送：

```json
{"type":"heartbeat"}
```

```json
{
  "type":"candidates.update",
  "endpoint_candidates":[{"address":"203.0.113.10:51820","kind":"stun"}]
}
```

## 二进制中继

```text
byte 0       协议版本 1
bytes 1..32  目标 WireGuard 公钥
bytes 33..   WireGuard 加密包
```

转发时 Durable Object 把公钥字段替换为来源节点公钥。不同网络使用不同 Durable Object，数据不会跨网络转发。
