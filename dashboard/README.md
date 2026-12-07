# netscale 控制服务

这是一个可直接自托管的 Go HTTP/WebSocket 服务，为 netscale 提供设备授权、网络目录、节点租约、实时 peer 事件和加密 WebSocket 中继。运行状态持久化到本地 SQLite 数据库，不依赖 Cloudflare、Wrangler 或外部数据库。

## Docker Compose 部署

在已安装 Docker Compose 的主机上运行[一键安装脚本](../README.md#一键安装)，并在菜单中选择 Dashboard。默认部署目录为 `./netscale-dashboard`，管理令牌保存在该目录的 `data/.env`。选择 Caddy 时，脚本会生成 `docker-compose.https.yaml`，证书存放在 `data/caddy/`。

重新运行脚本并选择原部署目录即可更新。默认镜像无法拉取时，脚本会下载公开源码并在本机用 Docker 构建。备份时先进入部署目录，执行 `docker compose stop`，复制 `data/` 和部署用的 Compose 文件，再执行 `docker compose start`。如启用了脚本配置的 Caddy，手动执行 Compose 命令时需加上 `-f docker-compose.yaml -f docker-compose.https.yaml`。

### 手动部署

源码中的 `.env.example` 与 `docker-compose.yaml` 位于同一目录。使用 GitHub Release 文件部署时，将下载的 `dashboard.env.example` 保存为 `.env.example`，与 `docker-compose.yaml` 放在一起。进入该目录后创建配置文件。

```bash
mkdir -p data
install -m 600 .env.example data/.env
```

编辑 `data/.env`，将 `openssl rand -hex 32` 生成的随机值填入 `ADMIN_TOKEN`，并按需设置外部访问地址。

```dotenv
ADMIN_TOKEN=替换为随机生成的管理令牌
PUBLIC_URL=https://control.example.com
```

推送 `main` 会更新 `ghcr.io/diiyw/netscale-dashboard:latest`，推送 Git 标签会发布对应的镜像标签。镜像支持 Linux amd64 和 arm64。首次发布后，在 GitHub 的软件包设置中将可见性设为公开，即可匿名拉取。参见 [GitHub 软件包可见性设置](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility#configuring-visibility-of-your-container-images-for-your-personal-account)。

启动服务或升级镜像时执行以下命令。

```bash
docker compose pull
docker compose up -d
```

可以通过健康检查确认服务已启动。

```bash
curl http://127.0.0.1:8787/v1/health
```

数据库位于 `data/state/netscale.db`。升级时保留 `data` 目录。可以在执行 Compose 命令的环境中设置 `NETSCALE_IMAGE` 以固定镜像标签。

### 从旧服务名升级

如果现有 Compose 已经使用 `./data/state:/data`，先在部署目录停止旧服务。

```bash
docker compose stop netscale-control
```

用新发布包中的 `docker-compose.yaml` 更新服务名和镜像地址，保留现有的 `data` 目录及自定义配置。若通过 `NETSCALE_IMAGE` 固定了旧镜像，需要更新该设置。然后运行 `docker compose pull` 和 `docker compose up -d`。

### 从旧命名卷迁移

如果旧容器使用 `netscale-data` 卷，先在旧 Compose 文件所在目录停止服务并复制数据，再使用新的 Compose 文件启动。将旧 `.env` 中的 `ADMIN_TOKEN`、`PUBLIC_URL` 等服务设置转移到 `data/.env`。

```bash
mkdir -p data/state
docker compose stop netscale-control
docker cp "$(docker compose ps -aq netscale-control):/data/." ./data/state/
```

如果旧版使用绑定目录 `./data:/data`，停止旧服务后，将 `data/netscale.json` 复制到 `data/state/netscale.json`。新容器首次初始化数据库时会自动导入该文件，原 JSON 文件可用于备份。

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

在仓库根目录使用 Go 构建控制服务。

```bash
go test ./...
CGO_ENABLED=0 go build -o ./dist/netscale-dashboard ./cmd/netscale-dashboard
ADMIN_TOKEN='replace-me' PUBLIC_URL='http://127.0.0.1:8787' ./dist/netscale-dashboard
```

也可以直接运行发布包中的 `netscale-dashboard`。Windows 使用 `netscale-dashboard.exe`。可执行文件包含 SQLite 驱动和 `/activate` 的 HTML/CSS 页面。

服务默认监听 `0.0.0.0:8787`，数据库位于 `./data/netscale.db`。首次初始化时会导入同目录的 `netscale.json`。若 `DATA_FILE` 仍指向旧 JSON 文件，服务会在同目录创建对应的 `.db` 文件。

## 配置

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `ADMIN_TOKEN` | 无 | 管理 API 的 Bearer token，生产环境必须设置 |
| `HOST` | `0.0.0.0` | 监听地址 |
| `PORT` | `8787` | 监听端口 |
| `DATA_FILE` | `./data/netscale.db` | SQLite 数据库路径 |
| `PUBLIC_URL` | 自动推断 | 外部访问地址，例如 `https://control.example.com` |
| `STUN_SERVERS` | `stun.l.google.com:19302` | 逗号分隔的 STUN 地址 |
| `DEFAULT_INTERFACE` | `netscale0` | 客户端 WireGuard 接口名 |
| `LISTEN_PORT` | `51820` | 客户端 WireGuard 监听端口 |
| `MTU` | `1420` | 客户端接口 MTU |
| `KEEPALIVE_SECONDS` | `25` | WireGuard persistent keepalive |
| `LEASE_SECONDS` | `90` | 在线节点租约 |
| `MAX_RELAY_PACKET_BYTES` | `65535` | 单个中继包上限 |
| `MAX_RELAY_BYTES_PER_MINUTE` | `67108864` | 每个连接每分钟中继流量上限 |

每个数据库由一个控制服务实例使用。停服后可复制数据库文件进行备份。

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
PATCH  /v1/admin/networks/:network_id
DELETE /v1/admin/networks/:network_id
POST   /v1/admin/networks/:network_id/rotate-join-token
DELETE /v1/admin/networks/:network_id/nodes/:public_key
```

### 修改虚拟网段

通过 `PATCH` 更新已有网络的 IPv4 CIDR。服务会将带主机位的输入规范化为网络地址。

```bash
curl -X PATCH https://control.example.com/v1/admin/networks/NETWORK_ID \
  -H 'Authorization: Bearer ADMIN_TOKEN' \
  -H 'Content-Type: application/json' \
  -d '{"cidr":"10.99.0.0/24"}'
```

迁移时，服务优先保留仍在新网段可用范围内的节点地址，并为其余节点重新分配地址。可用地址不足时返回 `409`。修改网段前先升级控制服务和客户端。更新网段会短暂中断该网络的连接，客户端会使用已有授权自动重连，并应用新的虚拟 IP 和路由。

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

转发时服务将公钥字段替换为来源节点公钥。不同网络拥有独立房间，数据不会跨网络转发。WireGuard 私钥保存在客户端。网络和节点表保存令牌的 SHA-256 摘要。待领取的授权结果暂存设备令牌，领取或过期后会删除。
