# netscale 当前架构

```mermaid
flowchart LR
    Admin["管理员 / 运维"]
    Browser["用户浏览器<br/>设备授权页"]
    STUN["外部 STUN 服务<br/>发现公网 UDP endpoint"]

    subgraph Control["自托管控制服务 · Node.js / TypeScript"]
        HTTP["HTTP / WebSocket Server<br/>反向代理后提供 HTTPS / WSS"]
        Router["Application Router<br/>健康检查、管理 API、设备授权"]
        Directory["NetworkDirectory<br/>待授权设备与用户码"]
        Rooms["RoomRegistry / NetworkRoom<br/>地址分配、在线租约、Peer 广播"]
        Relay["WebSocket Relay<br/>只转发 WireGuard 加密包"]
        Store[("JsonStore<br/>/data/netscale.json")]

        HTTP --> Router
        HTTP --> Rooms
        Router --> Directory
        Router --> Rooms
        Rooms --> Relay
        Directory <--> Store
        Rooms <--> Store
    end

    subgraph A["节点 A · Go 客户端"]
        CLI_A["netscale up<br/>授权、提权、重连"]
        State_A[("本地 state.json<br/>设备令牌 + WireGuard 私钥")]
        Node_A["Node Runtime<br/>Peer 事件与 5 秒回退策略"]
        WG_A["Userspace WireGuard<br/>TUN + UDP/Relay Bind"]
        OS_A["系统网络配置<br/>IP、MTU、路由"]

        CLI_A <--> State_A
        CLI_A --> Node_A
        Node_A --> WG_A
        Node_A --> OS_A
    end

    subgraph B["节点 B · Go 客户端"]
        CLI_B["netscale up"]
        State_B[("本地 state.json<br/>设备令牌 + WireGuard 私钥")]
        Node_B["Node Runtime"]
        WG_B["Userspace WireGuard<br/>TUN + UDP/Relay Bind"]
        OS_B["系统网络配置<br/>IP、MTU、路由"]

        CLI_B <--> State_B
        CLI_B --> Node_B
        Node_B --> WG_B
        Node_B --> OS_B
    end

    Admin -->|"Bearer ADMIN_TOKEN<br/>创建网络、轮换邀请码、撤销节点"| HTTP
    CLI_A -->|"HTTP：发起授权 / 轮询令牌"| HTTP
    CLI_B -->|"HTTP：发起授权 / 轮询令牌"| HTTP
    Browser -->|"邀请码批准设备"| HTTP

    Node_A <-->|"WSS：Peer 上下线、endpoint、heartbeat"| HTTP
    Node_B <-->|"WSS：Peer 上下线、endpoint、heartbeat"| HTTP
    WG_A <-->|"首选：UDP P2P<br/>WireGuard 加密流量"| WG_B
    WG_A -.->|"无握手时：WSS 中继<br/>仍为 WireGuard 加密包"| Relay
    Relay -.-> WG_B

    CLI_A -->|"STUN Binding"| STUN
    CLI_B -->|"STUN Binding"| STUN

    classDef external fill:#f6f7f9,stroke:#6b7280,color:#111827;
    classDef control fill:#e8f2ff,stroke:#2563eb,color:#111827;
    classDef client fill:#ecfdf3,stroke:#16803a,color:#111827;
    classDef storage fill:#fff7df,stroke:#b7791f,color:#111827;
    class Admin,Browser,STUN external;
    class HTTP,Router,Directory,Rooms,Relay control;
    class CLI_A,Node_A,WG_A,OS_A,CLI_B,Node_B,WG_B,OS_B client;
    class Store,State_A,State_B storage;
```

## 关键边界

- 控制面：设备授权、虚拟 IP 分配、在线租约、Peer 发现和 endpoint 更新通过 HTTP/WSS 完成。
- 数据面：优先使用节点间 UDP P2P；5 秒内没有 WireGuard 握手时，客户端把该 Peer 切换到 WebSocket Relay。
- 安全边界：WireGuard 私钥只写入客户端本地 `state.json`；控制服务保存公钥和令牌哈希，只能看到并转发加密后的 WireGuard 包。
- 持久化：当前控制服务使用单个 JSON 文件持久化网络、节点和待授权请求；在线 WebSocket 会话保存在进程内存中。
