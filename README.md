# netscale

`netscale` 是一个基于 WireGuard 的一键私有组网工具。自托管控制服务负责设备授权、地址分配、节点实时发现和加密流量中继；客户端不需要 TOML 配置文件。

## 运行客户端

在 Linux、macOS 或 Windows 的 Git Bash 中运行一键安装命令。

```bash
curl -fsSL https://github.com/diiyw/netscale/releases/latest/download/install.sh | bash
```

脚本根据系统和架构下载客户端，默认安装到 `~/.local/bin`。Windows 还会安装 `wintun.dll`。也可以手动解压对应的[发布包](#发布包)。

指定自托管地址并启动客户端。

```bash
~/.local/bin/netscale up -control-url https://control.example.com
```

客户端会自动生成 WireGuard 密钥、打开设备授权页面、领取虚拟 IP 和运行参数，然后配置本机网络。授权信息保存在系统用户配置目录的 `netscale/state.json`，文件权限为 `0600`。

重新授权：

```bash
netscale up -reset
```

也可以设置 `NETSCALE_CONTROL_URL`。正式发布时可以把地址编译进二进制：

```bash
go build -ldflags='-X main.defaultControlURL=https://control.example.com' ./cmd/netscale
```

Linux 和 macOS 会在浏览器授权完成后通过 `sudo` 自动提升权限；Windows 需要从管理员终端运行。

## 部署控制服务

控制服务是 Go HTTP/WebSocket 服务，不依赖 Cloudflare 或 Wrangler。可以在服务端主机上使用 Docker Compose 部署 `netscale-dashboard`。

在已安装 Docker Compose 的服务端运行以下命令。

```bash
curl -fsSL https://github.com/diiyw/netscale/releases/latest/download/install.sh | bash -s -- dashboard
```

脚本默认部署到 `./netscale-dashboard`，在 `data/.env` 中生成管理令牌，然后拉取镜像并启动。重新运行同一命令可更新镜像。可在 `dashboard` 后传入部署目录，或在 `client` 后传入客户端安装目录。

从源码目录手动部署时，执行以下命令。

```bash
cd dashboard
mkdir -p data
install -m 600 .env.example data/.env
# 编辑 data/.env，设置 ADMIN_TOKEN 和 PUBLIC_URL
docker compose pull
docker compose up -d
```

Compose 会从 GHCR 拉取 `ghcr.io/diiyw/netscale-dashboard:latest`，数据库位于 Compose 文件旁的 `data/state/netscale.db`。服务默认只映射到 `127.0.0.1:8787`。请通过 Caddy、Nginx 或其他反向代理提供 HTTPS，并确保 WebSocket upgrade 请求被转发。首次发布和旧版本迁移见 [控制服务部署说明](dashboard/README.md#docker-compose-部署)。

创建网络：

```bash
curl -X POST https://control.example.com/v1/admin/networks \
  -H 'Authorization: Bearer ADMIN_TOKEN' \
  -H 'Content-Type: application/json' \
  -d '{"name":"demo","cidr":"10.88.0.0/24"}'
```

响应中的 `invite_code` 用于浏览器设备授权。邀请码可以通过管理 API 轮换；已授权设备使用独立设备令牌，不受轮换影响。

已有网络可通过管理 API 修改虚拟网段。见 [修改虚拟网段](dashboard/README.md#修改虚拟网段)。

## 发布包

把 tag 推送到 GitHub 后，Actions 会自动发布 Linux、macOS、Windows 的 amd64 和 arm64 压缩包。每个包提供客户端 `netscale` 和控制服务 `netscale-dashboard`。Windows 包还包含客户端创建隧道所需的 `wintun.dll`，解压后请将它和 `netscale.exe` 放在同一目录。

控制服务二进制内嵌 SQLite 驱动和 HTML/CSS 设备授权页面。解压后即可启动。

```bash
ADMIN_TOKEN='replace-me' ./netscale-dashboard
```

Windows 使用 `netscale-dashboard.exe`。环境变量和反向代理配置见 [控制服务文档](dashboard/README.md)。

## 连接策略

- 节点通过控制服务的 WebSocket 实时接收 peer 上线、下线和 endpoint 更新。
- WireGuard 首先尝试 STUN candidate 的 UDP P2P 直连。
- 5 秒内没有完成 WireGuard 握手时，自动切换到 WebSocket 中继。
- 控制服务只转发 WireGuard 已加密数据，不持有或接收 WireGuard 私钥。

WebSocket 中继用于连通性兜底。大流量环境仍建议增加原生 UDP 中继，以避免 TCP 队头阻塞。
