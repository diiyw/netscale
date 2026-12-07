# netscale

`netscale` 是一个基于 WireGuard 的一键私有组网工具。自托管控制服务负责设备授权、地址分配、节点实时发现和加密流量中继；客户端不需要 TOML 配置文件。

## 部署控制服务

以下以一台安装了 Docker 和 Compose 插件的 Linux 服务器为例，镜像支持 amd64 和 arm64。将 `control.example.com` 替换为自己的域名，将 DNS 指向该服务器，并在防火墙或云安全组中放行 TCP 80 和 443。示例假设 Caddy 作为系统服务运行在同一台主机上。

### 1. 下载部署文件并配置服务

仓库为私有仓库。安装 GitHub CLI（`gh`），并使用有仓库访问权限的账号登录，下载最新发布版的 Compose 文件。已有源码时，也可以直接进入仓库的 `dashboard/` 目录，执行后续步骤。 [GitHub CLI 下载说明](https://cli.github.com/manual/gh_release_download)

```bash
gh auth login --hostname github.com
mkdir -p netscale-dashboard
cd netscale-dashboard
gh release download --repo diiyw/netscale --pattern docker-compose.yaml
```

首次部署时，用 OpenSSL 生成管理令牌并设置外部访问地址。已有部署可编辑 `data/.env` 中的 `PUBLIC_URL`，并保留原有令牌。

```bash
mkdir -p data
(
  umask 077
  set -C
  admin_token=$(openssl rand -hex 32) || exit 1
  printf 'ADMIN_TOKEN=%s\nPUBLIC_URL=https://control.example.com\n' "$admin_token" > data/.env
)
```

### 2. 拉取镜像并启动

将 `YOUR_GITHUB_USERNAME` 替换为有镜像读取权限的 GitHub 用户名。Docker 提示输入密码时，使用带 `read:packages` 权限的 GitHub Personal Access Token（classic）。 [GitHub Container Registry 认证说明](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry#authenticating-with-a-personal-access-token-classic)

```bash
docker login ghcr.io --username YOUR_GITHUB_USERNAME
docker compose pull
docker compose up -d
curl -fsS --retry 5 --retry-connrefused http://127.0.0.1:8787/v1/health
```

Compose 默认使用 `ghcr.io/diiyw/netscale-dashboard:latest`，只在主机的 `127.0.0.1:8787` 暴露服务。健康检查返回的 JSON 中应有 `"status":"ok"`。如果检查失败，可运行 `docker compose logs --tail=100 netscale-dashboard` 查看日志。

### 3. 配置 HTTPS 反向代理

在 `/etc/caddy/Caddyfile` 中为控制域名加入以下配置。Caddy 会自动申请 TLS 证书，并通过 `reverse_proxy` 转发 HTTP 和 WebSocket 请求。 [Caddy 自动 HTTPS](https://caddyserver.com/docs/automatic-https) · [Caddy 反向代理](https://caddyserver.com/docs/caddyfile/directives/reverse_proxy)

```caddyfile
control.example.com {
    reverse_proxy 127.0.0.1:8787
}
```

验证并重载配置，再从客户端所在网络检查公网地址。 [Caddy 系统服务](https://caddyserver.com/docs/running#using-the-service)

```bash
sudo caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile
sudo systemctl reload caddy
curl -fsS https://control.example.com/v1/health
```

使用 Nginx 时，可以参考 [Nginx 配置示例](dashboard/README.md#nginx-示例)。

### 4. 创建网络并生成邀请码

在服务端的 Compose 目录中运行以下命令。虚拟网段应避开各客户端已有的局域网和 VPN 网段。按需替换示例中的 `10.88.0.0/24`。

```bash
ADMIN_TOKEN=$(sed -n 's/^ADMIN_TOKEN=//p' data/.env)
curl -fsS -X POST https://control.example.com/v1/admin/networks \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"name":"demo","cidr":"10.88.0.0/24"}'
```

保存响应中的 `invite_code`，在客户端的设备授权页面填写。邀请码可以通过管理 API 轮换，已授权设备继续使用自己的设备令牌。 [管理 API](dashboard/README.md#创建和管理网络)

### 升级和备份

在部署目录中重新执行 `docker compose pull` 和 `docker compose up -d` 即可更新镜像。保留 `data/` 目录，其中 `data/.env` 存放配置，`data/state/netscale.db` 存放网络和设备数据。备份时可先执行 `docker compose stop`，复制整个 `data/`，再执行 `docker compose up -d`。

已有部署的迁移步骤见 [控制服务部署说明](dashboard/README.md#docker-compose-部署)。虚拟网段可通过管理 API 更新，参见 [修改虚拟网段](dashboard/README.md#修改虚拟网段)。

## 运行客户端

使用已登录的 GitHub CLI 下载对应系统和架构的发布包，也可以在浏览器登录后下载。下面以 Linux amd64 为例。 [GitHub Releases](https://github.com/diiyw/netscale/releases/latest)

```bash
gh release download --repo diiyw/netscale --pattern netscale-linux-amd64.tar.gz
mkdir -p ~/.local/bin
tar -xzf netscale-linux-amd64.tar.gz -C ~/.local/bin ./netscale
~/.local/bin/netscale up -control-url https://control.example.com
```

macOS 可解压对应的 `netscale-darwin-*.tar.gz`，从解压目录运行 `./netscale up -control-url https://control.example.com`。Windows 需将 `wintun.dll` 和 `netscale.exe` 解压到同一目录，并在管理员 PowerShell 中运行 `.\netscale.exe up -control-url https://control.example.com`。Linux 和 macOS 会在浏览器授权完成后通过 `sudo` 提升权限。

在浏览器打开客户端打印的授权链接，填写创建网络时取得的 `invite_code`。授权后客户端会打印分配到的虚拟 IP，再配置本机网卡。保持两个已加入同一网络的客户端运行，看到 `mesh is up` 后，从一台设备 `ping` 另一台设备的虚拟 IP。若两台设备均已上线但 `ping` 超时，检查对端防火墙是否允许 ICMP。

授权保存在用户配置目录的 `netscale/state.json`。需要重新授权时，在原启动命令末尾加入 `-reset`。也可以通过 `NETSCALE_CONTROL_URL` 指定控制服务地址，或在构建客户端时设置默认地址。

```bash
go build -ldflags='-X main.defaultControlURL=https://control.example.com' ./cmd/netscale
```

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
