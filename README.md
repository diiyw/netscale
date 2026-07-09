# netscale

`netscale` 是一个基于 `golang.zx2c4.com/wireguard` 的轻量级 CLI 组网工具。它使用统一二进制同时支持控制面服务端与客户端，通过 TOML 配置驱动，只有持有相同通信密钥的节点才会加入同一张虚拟网络，数据面走 WireGuard 端到端加密。

当前版本提供一个可运行的跨平台 MVP：

- 同一二进制支持 `server` / `client` / `both` 三种运行模式
- TOML 配置管理网络名、通信密钥、自定义虚拟 IP、监听端口和控制面地址
- 客户端支持自定义路由前缀，方便一台机器同时演示多个节点
- 控制面服务端负责节点注册、按通信密钥隔离网络、分发对等节点的 endpoint candidate
- 客户端使用 `wireguard-go` 创建 TUN 并下发 peers，当前基于 WireGuard endpoint 交换尝试进行 P2P 直连
- 相同 `network.key` 会被同时用于准入分组和派生 WireGuard preshared key
- 控制面不再明文上传 `network.key`，而是使用带时间戳的 HMAC 请求签名
- 控制面支持可选 HTTPS/TLS
- 控制面状态会落到本地 SQLite，使用 `turso.tech/database/tursogo`，重启后可恢复注册表、tombstone 和 ICE offer
- 控制面内置 Web 节点面板，可查看节点名称、IP、在线时间和离线时间
- 接口地址和路由配置已实现 Linux、macOS、Windows 三个平台
- 支持基于 mDNS 的内网控制面自动发现，并用共享密钥校验发现结果
- 控制面协议已支持携带多份 endpoint candidate，为后续接入 ICE / WebRTC 打洞信令预留扩展位

## 快速开始

生成节点密钥：

```bash
go run ./cmd/netscale keygen
```

准备一个统一配置文件：

```bash
cp ./examples/netscale.toml ./netscale.toml
```

启动只包含控制面的服务端：

```bash
go run ./cmd/netscale run -config ./netscale.toml
```

启动只包含客户端的节点：

```bash
sudo go run ./cmd/netscale run -config ./netscale.toml
```

如果要在同一进程里同时跑控制面和客户端，把 `mode` 改成 `both` 即可。

## 配置说明

客户端和服务端现在使用同一个 TOML 结构。`[server]` 和 `[client]` 同时存在，`mode` 可以是 `server`、`client` 或 `both`。

```toml
mode = "both"

[network]
name = "demo"
key = "replace-with-your-shared-secret"
cidr = "10.88.0.0/24"

[server]
listen = ":8080"
peer_ttl = "90s"
cleanup_interval = "30s"
read_header_timeout = "5s"
state_db_path = "netscale-control.db"
admin_password = ""
tls_cert_file = ""
tls_key_file = ""
cluster_peers = []
cluster_sync_interval = "30s"
cluster_insecure_skip_verify = false

[client]
node_name = "node-a"
active_control_url = ""
control_urls = ["http://127.0.0.1:8080"]
interface = "netscale0"
address = "10.88.0.2/32"
routes = ["10.88.0.0/24"]
listen_port = 51820
private_key = "replace-with-hex-private-key"
insecure_skip_verify = false
healthcheck_timeout = "2s"
persistent_keepalive_seconds = 25
register_interval = "20s"
mtu = 1420

[discovery]
enabled = false
service = "_netscale._tcp"
domain = "local."
browse_timeout = "5s"

[nat]
stun_servers = []
gather_timeout = "3s"

[ice]
enabled = false
connect_timeout = "8s"
poll_interval = "500ms"
```

使用方式：

- 服务端：`mode = "server"`，只启动控制面
- 客户端：`mode = "client"`，只启动 WireGuard 节点
- 双模式：`mode = "both"`，同进程同时启动控制面和客户端
- `mode = "both"` 且 `client.active_control_url` 为空时，会自动使用 `server.listen` 推导本机控制面地址；如果配置了 TLS，会自动推导为 `https://`
- `discovery.enabled = true` 且客户端 `active_control_url` 为空时，会先通过 mDNS 在局域网里发现控制面
- `client.control_urls` 可以提供静态回退地址列表；mDNS 失败或当前控制面失联时，客户端会按顺序尝试这些地址
- 客户端会先请求每个候选入口的 `/v1/health`，把属于同一网络且健康的服务端排到前面
- `nat.stun_servers` 可以配置一个或多个 STUN 服务，客户端会在每次注册前用自己的 `listen_port` 探测 server-reflexive candidate，并一并上报给控制面
- `ice.enabled = true` 时，客户端会在首次启动阶段针对每个 peer 做一次 `pion/ice` preflight：通过控制面交换 ICE offer，完成一轮真实连通性检查，再把选中的远端地址写回 WireGuard peer endpoint
- `client.routes` 为空时默认下发 `network.cidr`；如果一台机器上要同时跑多个客户端，建议改成每个 peer 的 `/32` 路由避免冲突
- 未启用的一侧可以保留在同一个文件里，程序会忽略非当前运行侧的必填项校验
- `server.cluster_peers` 可以配置其它控制面入口，服务端会异步复制注册/注销/ICE offer 事件，并周期性拉取快照补账
- `server.state_db_path` 默认是 `netscale-control.db`；服务端会把控制面状态写入这个 SQLite 文件，便于重启恢复

## 控制面安全

- 节点注册和注销请求不再明文传输 `network.key`
- 客户端会使用 `network.key` 对请求内容和时间戳做 HMAC-SHA256 签名
- 服务端校验签名和时间窗口后才接受请求
- 如果你配置 `server.tls_cert_file` 和 `server.tls_key_file`，控制面会直接启用 HTTPS
- 自签名证书联调时，可以在客户端临时设置 `client.insecure_skip_verify = true`
- mDNS 广播也会附带一个基于 `network.key` 的发现签名，客户端只接受能被同一把密钥验证的服务端
- 控制面还提供 `/v1/health`，客户端会用它做入口探活和网络身份校验
- 控制面还提供 `/admin/nodes` Web 面板和 `/v1/nodes` JSON 接口，用于查看当前网络节点列表；配置 `server.admin_password` 后需要输入正确密码才能读取
- 控制面之间的集群同步也使用同一网络密钥做 HMAC 签名

## Web 节点面板

建议先在服务端配置访问密码：

```toml
[server]
admin_password = "replace-with-a-strong-password"
```

服务端启动后，可以在浏览器打开：

```text
http://127.0.0.1:8080/admin/nodes
```

面板会展示每个节点的状态、名称、IP、在线时间和离线时间，并每 5 秒自动刷新。需要程序化读取时，也可以请求：

```text
GET /v1/nodes
```

如果配置了 `server.admin_password`，JSON 接口请求需要带密码：

```bash
curl -H 'X-Netscale-Admin-Password: replace-with-a-strong-password' \
  http://127.0.0.1:8080/v1/nodes
```

也可以使用 Basic Auth，用户名可任意填写，服务端只校验密码。生产环境仍建议启用 HTTPS，避免面板密码被明文传输。

## 控制面集群

如果你要部署多个控制面入口，可以在每台服务端上配置：

```toml
[server]
cluster_peers = [
  "https://control-a.example",
  "https://control-b.example",
]
cluster_sync_interval = "30s"
cluster_insecure_skip_verify = false
```

开启后：

- 本地收到的注册/注销事件会异步复制到其它控制面
- 每台控制面还会周期性向其它 peer 拉取快照，修复短暂掉线期间错过的事件
- 客户端切换到备用控制面时，更容易拿到一致的 peer 注册视图

当前这一版会同步注册表、删除 tombstone 和短生命周期的 ICE offer；这些控制面状态也会写入本地 SQLite，在单实例重启后恢复。

## 内网发现

如果客户端和服务端在同一个二层网络里，可以开启：

```toml
[discovery]
enabled = true
service = "_netscale._tcp"
domain = "local."
browse_timeout = "5s"
```

开启后：

- 服务端会通过 mDNS 广播控制面端口、协议和网络标识
- 客户端在 `client.active_control_url = ""` 时会自动浏览同一局域网里的 `netscale` 服务
- 只有共享相同 `network.key` 的广播才会被接受
- 如果同时配置了 `client.control_urls`，发现失败后会自动回退到这些静态入口
- 回退前客户端会先探测每个静态入口的健康状态，优先连接健康的控制面

这条发现链路依赖本地网络允许 mDNS 多播。如果网络设备屏蔽了 mDNS，客户端会在 `browse_timeout` 后回报发现失败。

## 本机双节点演示

仓库里带了一套本机联调样例：

- [node-a.toml](/home/zhuoh/workspace/netscale/examples/local/node-a.toml)：`mode = "both"`，同时跑控制面和客户端
- [node-b.toml](/home/zhuoh/workspace/netscale/examples/local/node-b.toml)：`mode = "client"`，优先通过 mDNS 自动发现 `node-a`，失败时回退到本机静态入口

这两个配置特地使用了不同的：

- WireGuard 接口名：`netscale-a` / `netscale-b`
- 监听端口：`51820` / `51821`
- 路由前缀：互相只路由对端 `/32`，避免同机抢占整段 `10.88.0.0/24`
- 内网发现：`node-b` 不再写死 `active_control_url`，而是通过 mDNS 自动找到 `node-a`
- 控制面监听：示例使用 `:18080` / `:18443`，方便 mDNS 发现后的局域网地址直接连通

运行步骤：

```bash
sudo go run ./cmd/netscale run -config ./examples/local/node-a.toml
```

```bash
sudo go run ./cmd/netscale run -config ./examples/local/node-b.toml
```

启动后可以在本机查看接口和 peer：

```bash
ip addr show dev netscale-a
ip addr show dev netscale-b
```

```bash
sudo wg show
```

也可以尝试从其中一个接口地址 ping 对端：

```bash
ping 10.88.0.3
ping 10.88.0.2
```

## 本机 HTTPS 演示

如果你想顺手把控制面 HTTPS 也一起跑起来，可以使用这组配置：

- [https-node-a.toml](/home/zhuoh/workspace/netscale/examples/local/https-node-a.toml)：`mode = "both"`，本机控制面启用 TLS
- [https-node-b.toml](/home/zhuoh/workspace/netscale/examples/local/https-node-b.toml)：`mode = "client"`，优先通过 mDNS 自动发现 HTTPS 控制面，失败时回退到静态 HTTPS 入口
- [generate-dev-cert.sh](/home/zhuoh/workspace/netscale/scripts/generate-dev-cert.sh)：生成本机自签名证书到 `.tmp/certs/`

先生成开发证书：

```bash
./scripts/generate-dev-cert.sh
```

然后启动第一个节点：

```bash
sudo go run ./cmd/netscale run -config ./examples/local/https-node-a.toml
```

再启动第二个节点：

```bash
sudo go run ./cmd/netscale run -config ./examples/local/https-node-b.toml
```

这套示例默认启用了：

- `server.tls_cert_file` / `server.tls_key_file`
- `discovery.enabled = true`，客户端通过 mDNS 自动发现 `https://` 控制面
- `client.insecure_skip_verify = true`

最后这一项只建议用于本机开发联调。生产环境里更推荐使用受信任证书，并把 `client.insecure_skip_verify` 设回 `false`。

## 限制

- 系统层接口配置目前覆盖 Linux、macOS、Windows；其他平台仍会报未实现。
- 当前 P2P 建链依赖控制面分发的 endpoint candidate，再由 WireGuard 选择首选 endpoint 发起直连；适用于可直连或较友好的 NAT 场景。
- 目前已经接入 STUN candidate 收集和启动阶段的 ICE preflight，但还没有做到 WireGuard 与 ICE 长期复用同一个 UDP socket，所以这仍不是完整 WebRTC 意义上的持续 NAT 穿透。
- 当前 ICE preflight 只发生在客户端启动、WireGuard 抢占 `listen_port` 之前。对已经在线且未同时参与 preflight 的老节点，仍会回退到普通 endpoint candidate 直连。
- Linux / macOS 运行客户端通常需要 root 权限或具备创建 TUN、修改路由的能力；Windows 通常需要管理员权限。
- Windows 侧依赖 `powershell` 配置接口和路由，WireGuard TUN 依赖 `wintun`。
- 生产环境仍建议为控制面启用 HTTPS；HMAC 签名解决了共享密钥明文上传问题，但不能替代 TLS 对元数据和服务端身份的保护。
