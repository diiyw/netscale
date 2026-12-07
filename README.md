# netscale

`netscale` 是一个基于 WireGuard 的一键私有组网工具。自托管控制服务负责设备授权、地址分配、节点实时发现和加密流量中继；客户端不需要 TOML 配置文件。

## 一键安装

先安装 GitHub CLI。仓库为私有仓库，首次使用请运行 `gh auth login --hostname github.com`。在 Bash 终端运行以下命令。Windows 使用 Git Bash。

```bash
gh api -H 'Accept: application/vnd.github.raw+json' repos/diiyw/netscale/contents/install.sh | bash
```

已有源码时，从仓库根目录运行 `bash install.sh` 即可打开相同的菜单。

- 选 `1` 部署 Dashboard。服务器需要 Docker 和 Compose 插件。脚本会生成管理令牌、启动服务，并在首次组网时提示创建邀请码。填入 `https://你的域名` 后可让脚本部署 Caddy。使用此选项前，将域名指向服务器，并开放 TCP 80 和 443。留空可在服务器本机访问，已有反向代理时可填入外部 URL 并跳过 Caddy。
- 选 `2` 安装客户端。脚本会下载对应系统和架构的版本。填入 Dashboard 的控制地址后会启动客户端。在打开的网页上填入邀请码即可入网。Windows 上请从管理员 Git Bash 启动客户端。

如果 GHCR 要求认证，按提示输入有镜像读取权限的 GitHub 用户名和带 `read:packages` 权限的 classic token。 [GitHub Container Registry 认证说明](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry#authenticating-with-a-personal-access-token-classic)

更新时重新运行安装命令，选择相同的组件和目录。Dashboard 的配置和数据库保存在部署目录的 `data/` 中。 [手动部署、备份和管理](dashboard/README.md#docker-compose-部署)

可用 `bash install.sh dashboard [目录]` 或 `bash install.sh client [目录]` 无交互运行脚本。客户端也可通过 `netscale up -control-url https://control.example.com` 启动。需要重新授权时，在启动命令末尾加上 `-reset`。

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
