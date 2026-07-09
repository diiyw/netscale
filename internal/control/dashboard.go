package control

import (
	"crypto/subtle"
	"net/http"
	"strings"
	"time"

	"github.com/zhuoh/netscale/internal/config"
)

const adminPasswordHeader = "X-Netscale-Admin-Password"

func registerNodeRoutes(mux *http.ServeMux, cfg *config.Config, registry *registry) {
	mux.HandleFunc(nodesPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if !authorizeAdminRequest(cfg, r) {
			writeError(w, http.StatusUnauthorized, "admin password required")
			return
		}

		writeJSON(w, http.StatusOK, buildNodesResponse(cfg, registry))
	})

	mux.HandleFunc(adminNodesPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(adminNodesHTML))
	})
}

func authorizeAdminRequest(cfg *config.Config, r *http.Request) bool {
	expected := strings.TrimSpace(cfg.Server.AdminPassword)
	if expected == "" {
		return true
	}

	candidate := r.Header.Get(adminPasswordHeader)
	if candidate == "" {
		_, password, ok := r.BasicAuth()
		if ok {
			candidate = password
		}
	}
	if candidate == "" || len(candidate) != len(expected) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(expected)) == 1
}

func buildNodesResponse(cfg *config.Config, registry *registry) NodesResponse {
	now := time.Now().UTC()
	networkID := NetworkID(cfg.Network)
	return NodesResponse{
		NetworkID:   networkID,
		NetworkName: cfg.Network.Name,
		NetworkCIDR: cfg.Network.CIDR,
		GeneratedAt: now,
		Nodes:       registry.listNodes(networkID, now),
	}
}

const adminNodesHTML = `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>netscale 节点面板</title>
  <style>
    :root {
      color-scheme: light;
      --bg: #f6f7f9;
      --panel: #ffffff;
      --text: #111827;
      --muted: #667085;
      --border: #d8dde6;
      --online: #138a4b;
      --offline: #a33b30;
      --accent: #1769aa;
      --soft: #eef2f7;
      font-family: Inter, ui-sans-serif, system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
    }

    * {
      box-sizing: border-box;
    }

    body {
      margin: 0;
      background: var(--bg);
      color: var(--text);
    }

    .shell {
      min-height: 100vh;
      display: grid;
      grid-template-rows: auto 1fr;
    }

    header {
      border-bottom: 1px solid var(--border);
      background: var(--panel);
    }

    .header-inner,
    main {
      width: min(1180px, calc(100vw - 32px));
      margin: 0 auto;
    }

    .header-inner {
      min-height: 72px;
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 20px;
    }

    h1 {
      margin: 0;
      font-size: 22px;
      line-height: 1.2;
      font-weight: 700;
      letter-spacing: 0;
    }

    .network {
      margin-top: 6px;
      color: var(--muted);
      font-size: 13px;
      line-height: 1.5;
      overflow-wrap: anywhere;
    }

    .toolbar {
      display: flex;
      align-items: center;
      gap: 10px;
      flex-wrap: wrap;
      justify-content: flex-end;
    }

    .status-pill {
      display: inline-flex;
      align-items: center;
      min-height: 32px;
      padding: 0 12px;
      border: 1px solid var(--border);
      border-radius: 999px;
      color: var(--muted);
      background: var(--soft);
      font-size: 13px;
      white-space: nowrap;
    }

    button {
      min-height: 36px;
      border: 1px solid var(--border);
      border-radius: 6px;
      background: var(--panel);
      color: var(--text);
      font: inherit;
      font-size: 14px;
      padding: 0 12px;
      cursor: pointer;
    }

    button:hover {
      border-color: var(--accent);
      color: var(--accent);
    }

    main {
      padding: 22px 0 40px;
    }

    .summary {
      display: grid;
      grid-template-columns: repeat(3, minmax(0, 1fr));
      gap: 12px;
      margin-bottom: 16px;
    }

    .metric {
      min-height: 84px;
      border: 1px solid var(--border);
      border-radius: 8px;
      background: var(--panel);
      padding: 14px 16px;
    }

    .metric-label {
      color: var(--muted);
      font-size: 13px;
    }

    .metric-value {
      margin-top: 8px;
      font-size: 28px;
      font-weight: 700;
      line-height: 1;
      letter-spacing: 0;
    }

    .table-wrap {
      overflow-x: auto;
      border: 1px solid var(--border);
      border-radius: 8px;
      background: var(--panel);
    }

    table {
      width: 100%;
      min-width: 760px;
      border-collapse: collapse;
      table-layout: fixed;
    }

    th,
    td {
      padding: 13px 16px;
      border-bottom: 1px solid var(--border);
      text-align: left;
      vertical-align: middle;
      font-size: 14px;
      line-height: 1.45;
    }

    th {
      color: var(--muted);
      font-weight: 600;
      background: #fbfcfd;
    }

    tr:last-child td {
      border-bottom: 0;
    }

    .col-status { width: 108px; }
    .col-name { width: 26%; }
    .col-address { width: 20%; }
    .col-time { width: 22%; }

    .node-name {
      font-weight: 650;
      overflow-wrap: anywhere;
    }

    .public-key {
      margin-top: 3px;
      color: var(--muted);
      font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
      font-size: 12px;
      overflow-wrap: anywhere;
    }

    .badge {
      display: inline-flex;
      align-items: center;
      gap: 7px;
      height: 28px;
      padding: 0 10px;
      border-radius: 999px;
      font-size: 13px;
      font-weight: 650;
      white-space: nowrap;
    }

    .badge::before {
      content: "";
      width: 8px;
      height: 8px;
      border-radius: 999px;
      background: currentColor;
    }

    .badge.online {
      color: var(--online);
      background: #e8f5ee;
    }

    .badge.offline {
      color: var(--offline);
      background: #fbeeea;
    }

    .time-note {
      color: var(--muted);
      font-size: 12px;
      margin-top: 2px;
    }

    .empty {
      min-height: 160px;
      display: grid;
      place-items: center;
      color: var(--muted);
      border: 1px dashed var(--border);
      border-radius: 8px;
      background: var(--panel);
      font-size: 14px;
    }

    .login {
      max-width: 420px;
      border: 1px solid var(--border);
      border-radius: 8px;
      background: var(--panel);
      padding: 20px;
    }

    .login h2 {
      margin: 0 0 14px;
      font-size: 18px;
      line-height: 1.3;
      letter-spacing: 0;
    }

    .login-row {
      display: grid;
      grid-template-columns: 1fr auto;
      gap: 10px;
    }

    input[type="password"] {
      min-height: 36px;
      width: 100%;
      border: 1px solid var(--border);
      border-radius: 6px;
      color: var(--text);
      background: var(--panel);
      font: inherit;
      font-size: 14px;
      padding: 0 10px;
    }

    input[type="password"]:focus {
      border-color: var(--accent);
      outline: 2px solid #d7e9f7;
      outline-offset: 1px;
    }

    .login-error {
      min-height: 18px;
      margin-top: 10px;
      color: var(--offline);
      font-size: 13px;
    }

    .error {
      color: var(--offline);
      border-color: #efb7ad;
      background: #fff5f3;
    }

    @media (max-width: 720px) {
      .header-inner {
        min-height: 108px;
        align-items: flex-start;
        flex-direction: column;
        justify-content: center;
        padding: 16px 0;
      }

      .toolbar {
        justify-content: flex-start;
      }

      .summary {
        grid-template-columns: 1fr;
      }

      .login-row {
        grid-template-columns: 1fr;
      }
    }
  </style>
</head>
<body>
  <div class="shell">
    <header>
      <div class="header-inner">
        <div>
          <h1>netscale 节点</h1>
          <div class="network" id="network">加载中</div>
        </div>
        <div class="toolbar">
          <span class="status-pill" id="updated">等待刷新</span>
          <button type="button" id="refresh">刷新</button>
          <button type="button" id="logout" hidden>退出</button>
        </div>
      </div>
    </header>

    <main>
      <section class="summary" aria-label="节点概览">
        <div class="metric">
          <div class="metric-label">全部节点</div>
          <div class="metric-value" id="total">0</div>
        </div>
        <div class="metric">
          <div class="metric-label">在线</div>
          <div class="metric-value" id="online">0</div>
        </div>
        <div class="metric">
          <div class="metric-label">离线</div>
          <div class="metric-value" id="offline">0</div>
        </div>
      </section>

      <section id="content"></section>
    </main>
  </div>

  <script>
    const els = {
      network: document.getElementById("network"),
      updated: document.getElementById("updated"),
      refresh: document.getElementById("refresh"),
      logout: document.getElementById("logout"),
      total: document.getElementById("total"),
      online: document.getElementById("online"),
      offline: document.getElementById("offline"),
      content: document.getElementById("content")
    };
    const passwordStorageKey = "netscale.admin.password";
    let adminPassword = window.sessionStorage.getItem(passwordStorageKey) || "";

    const formatter = new Intl.DateTimeFormat("zh-CN", {
      year: "numeric",
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit"
    });

    function formatTime(value) {
      if (!value) return "--";
      const date = new Date(value);
      if (Number.isNaN(date.getTime())) return "--";
      return formatter.format(date);
    }

    function shortKey(value) {
      if (!value) return "";
      if (value.length <= 18) return value;
      return value.slice(0, 10) + "..." + value.slice(-8);
    }

    function resetMetrics() {
      els.network.textContent = "等待认证";
      els.updated.textContent = "未登录";
      els.total.textContent = "0";
      els.online.textContent = "0";
      els.offline.textContent = "0";
    }

    function renderLogin(message) {
      resetMetrics();
      els.logout.hidden = true;
      els.refresh.disabled = true;
      els.content.innerHTML = '<form class="login" id="login-form">' +
        '<h2>输入访问密码</h2>' +
        '<div class="login-row">' +
          '<input id="password" type="password" autocomplete="current-password" autofocus>' +
          '<button type="submit">进入</button>' +
        '</div>' +
        '<div class="login-error" id="login-error">' + escapeHtml(message || "") + '</div>' +
      '</form>';

      const form = document.getElementById("login-form");
      const passwordInput = document.getElementById("password");
      form.addEventListener("submit", (event) => {
        event.preventDefault();
        adminPassword = passwordInput.value;
        window.sessionStorage.setItem(passwordStorageKey, adminPassword);
        loadNodes();
      });
      passwordInput.focus();
    }

    function requestHeaders() {
      const headers = { "Accept": "application/json" };
      if (adminPassword) headers["X-Netscale-Admin-Password"] = adminPassword;
      return headers;
    }

    function render(response) {
      const nodes = response.nodes || [];
      const online = nodes.filter((node) => node.status === "online").length;
      const offline = nodes.length - online;

      els.network.textContent = response.network_name + " / " + response.network_cidr + " / " + response.network_id;
      els.updated.textContent = "更新于 " + formatTime(response.generated_at);
      els.total.textContent = String(nodes.length);
      els.online.textContent = String(online);
      els.offline.textContent = String(offline);
      els.logout.hidden = !adminPassword;
      els.refresh.disabled = false;

      if (nodes.length === 0) {
        els.content.innerHTML = '<div class="empty">暂无节点</div>';
        return;
      }

      const rows = nodes.map((node) => {
        const statusText = node.status === "online" ? "在线" : "离线";
        const offlineText = node.offline_at ? formatTime(node.offline_at) : formatTime(node.expires_at);
        const offlineNote = node.offline_at ? "" : '<div class="time-note">预计过期</div>';
        return '<tr>' +
          '<td><span class="badge ' + node.status + '">' + statusText + '</span></td>' +
          '<td><div class="node-name">' + escapeHtml(node.node_name || "--") + '</div><div class="public-key">' + escapeHtml(shortKey(node.public_key)) + '</div></td>' +
          '<td>' + escapeHtml(node.address || "--") + '</td>' +
          '<td>' + formatTime(node.online_at) + '</td>' +
          '<td>' + offlineText + offlineNote + '</td>' +
        '</tr>';
      }).join("");

      els.content.innerHTML = '<div class="table-wrap"><table>' +
        '<thead><tr>' +
          '<th class="col-status">状态</th>' +
          '<th class="col-name">名称</th>' +
          '<th class="col-address">IP</th>' +
          '<th class="col-time">在线时间</th>' +
          '<th class="col-time">离线时间</th>' +
        '</tr></thead>' +
        '<tbody>' + rows + '</tbody>' +
      '</table></div>';
    }

    function escapeHtml(value) {
      return String(value)
        .replaceAll("&", "&amp;")
        .replaceAll("<", "&lt;")
        .replaceAll(">", "&gt;")
        .replaceAll('"', "&quot;")
        .replaceAll("'", "&#039;");
    }

    async function loadNodes() {
      els.refresh.disabled = true;
      try {
        const response = await fetch("/v1/nodes", { headers: requestHeaders() });
        if (response.status === 401) {
          const message = adminPassword ? "密码不正确" : "请输入访问密码";
          window.sessionStorage.removeItem(passwordStorageKey);
          adminPassword = "";
          renderLogin(message);
          return;
        }
        if (!response.ok) throw new Error(response.status + " " + response.statusText);
        render(await response.json());
        els.updated.classList.remove("error");
      } catch (error) {
        els.updated.textContent = "刷新失败";
        els.updated.classList.add("error");
      } finally {
        if (adminPassword || els.content.querySelector(".login") === null) {
          els.refresh.disabled = false;
        }
      }
    }

    els.refresh.addEventListener("click", loadNodes);
    els.logout.addEventListener("click", () => {
      window.sessionStorage.removeItem(passwordStorageKey);
      adminPassword = "";
      renderLogin("");
    });
    loadNodes();
    window.setInterval(() => {
      if (!adminPassword && els.content.querySelector(".login") !== null) return;
      loadNodes();
    }, 5000);
  </script>
</body>
</html>
`
