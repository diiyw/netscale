# netscale

`netscale` 是一个基于 WireGuard、Cloudflare Workers 和 Durable Objects 的一键私有组网工具。Worker 负责设备授权、地址分配、节点实时发现和加密流量中继；客户端不再需要 TOML 配置文件。

## 使用

首次启动：

```bash
netscale up
```

客户端会自动完成以下步骤：

1. 在本机生成 WireGuard 密钥。
2. 打开 Worker 的设备授权页面。
3. 用户粘贴网络邀请码并批准设备。
4. CLI 自动领取设备令牌、虚拟 IP、STUN 和 WireGuard 参数。
5. Linux/macOS 自动请求管理员权限，配置 TUN、路由和 peers，然后保持运行。

授权信息保存在系统用户配置目录的 `netscale/state.json`，文件权限为 `0600`。之后再次执行 `netscale up` 会直接启动，不再要求配置或授权。

重新授权：

```bash
netscale up -reset
```

临时指定控制面：

```bash
netscale up -control-url https://control.example.com
```

也可以设置 `NETSCALE_CONTROL_URL`。正式发布时建议把 Worker 地址编译进二进制：

```bash
go build -ldflags='-X main.defaultControlURL=https://control.example.com' ./cmd/netscale
```

Linux 和 macOS 会在浏览器授权完成后通过 `sudo` 自动提升权限；Windows 需要从管理员终端运行。

## 部署 Worker

```bash
cd dashboard
npm install
npx wrangler secret put ADMIN_TOKEN
npm run deploy
```

创建网络：

```bash
curl -X POST https://control.example.com/v1/admin/networks \
  -H 'Authorization: Bearer ADMIN_TOKEN' \
  -H 'Content-Type: application/json' \
  -d '{"name":"demo","cidr":"10.88.0.0/24"}'
```

响应中的 `invite_code` 用于浏览器设备授权。邀请码可通过管理 API 轮换，已授权设备使用独立设备令牌，不受轮换影响。

Worker 的运行参数位于 [dashboard/wrangler.jsonc](dashboard/wrangler.jsonc)：

- `STUN_SERVERS`
- `DEFAULT_INTERFACE`
- `LISTEN_PORT`
- `MTU`
- `KEEPALIVE_SECONDS`
- `LEASE_SECONDS`
- 中继包大小和每分钟流量限制

完整 API 和中继帧协议见 [dashboard/README.md](dashboard/README.md)。

## 连接策略

- 节点通过 Worker WebSocket 实时接收 peer 上线、下线和 endpoint 更新。
- WireGuard 首先尝试 STUN candidate 的 UDP P2P 直连。
- 5 秒内没有完成 WireGuard 握手时，自动切换到 Durable Object WebSocket 中继。
- Worker 只转发 WireGuard 已加密数据，不持有或接收 WireGuard 私钥。

WebSocket 中继用于连通性兜底。大流量环境仍建议增加原生 UDP 中继，以避免 TCP 队头阻塞。
