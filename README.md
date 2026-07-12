# netscale

`netscale` 是一个基于 WireGuard 的一键私有组网工具。自托管控制服务负责设备授权、地址分配、节点实时发现和加密流量中继；客户端不需要 TOML 配置文件。

## 使用

首次启动：

```bash
netscale up
```

客户端会自动生成 WireGuard 密钥、打开设备授权页面、领取虚拟 IP 和运行参数，然后配置本机网络。授权信息保存在系统用户配置目录的 `netscale/state.json`，文件权限为 `0600`。

重新授权：

```bash
netscale up -reset
```

指定自托管控制服务：

```bash
netscale up -control-url https://control.example.com
```

也可以设置 `NETSCALE_CONTROL_URL`。正式发布时可以把地址编译进二进制：

```bash
go build -ldflags='-X main.defaultControlURL=https://control.example.com' ./cmd/netscale
```

Linux 和 macOS 会在浏览器授权完成后通过 `sudo` 自动提升权限；Windows 需要从管理员终端运行。

## 部署控制服务

控制服务是普通的 Node.js HTTP/WebSocket 服务，不依赖 Cloudflare 或 Wrangler。推荐用 Docker Compose 启动：

```bash
cd dashboard
cp .env.example .env
# 编辑 .env，至少设置 ADMIN_TOKEN 和 PUBLIC_URL
docker compose up -d --build
```

服务默认只映射到 `127.0.0.1:8787`。请通过 Caddy、Nginx 或其他反向代理提供 HTTPS，并确保 WebSocket upgrade 请求被转发。完整说明见 [dashboard/README.md](dashboard/README.md)。

创建网络：

```bash
curl -X POST https://control.example.com/v1/admin/networks \
  -H 'Authorization: Bearer ADMIN_TOKEN' \
  -H 'Content-Type: application/json' \
  -d '{"name":"demo","cidr":"10.88.0.0/24"}'
```

响应中的 `invite_code` 用于浏览器设备授权。邀请码可以通过管理 API 轮换；已授权设备使用独立设备令牌，不受轮换影响。

## 连接策略

- 节点通过控制服务的 WebSocket 实时接收 peer 上线、下线和 endpoint 更新。
- WireGuard 首先尝试 STUN candidate 的 UDP P2P 直连。
- 5 秒内没有完成 WireGuard 握手时，自动切换到 WebSocket 中继。
- 控制服务只转发 WireGuard 已加密数据，不持有或接收 WireGuard 私钥。

WebSocket 中继用于连通性兜底。大流量环境仍建议增加原生 UDP 中继，以避免 TCP 队头阻塞。
