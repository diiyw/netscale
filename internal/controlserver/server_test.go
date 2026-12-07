package controlserver

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestControlService(t *testing.T) {
	config := testConfig(t)
	app, server := startTestServer(t, config)
	firstKey, secondKey := strings.Repeat("11", 32), strings.Repeat("22", 32)
	var created struct {
		Network    network
		InviteCode string `json:"invite_code"`
	}
	call(t, server, "POST", "/v1/admin/networks", "admin", `{"name":"demo","cidr":"10.88.0.42/29"}`, 201, &created)
	id := created.Network.ID
	adminPath := "/v1/admin/networks/" + id
	if created.Network.CIDR != "10.88.0.40/29" {
		t.Fatalf("network CIDR = %q", created.Network.CIDR)
	}

	first := enroll(t, server, firstKey, created.InviteCode)
	second := enroll(t, server, secondKey, created.InviteCode)
	if first.Node.Address != "10.88.0.41/32" || second.Node.Address != "10.88.0.42/32" {
		t.Fatalf("unexpected addresses %q and %q", first.Node.Address, second.Node.Address)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	alice := dialDevice(t, ctx, first)
	defer alice.CloseNow()
	expectMessage(t, ctx, alice, "welcome")
	bob := dialDevice(t, ctx, second)
	defer bob.CloseNow()
	welcome := expectMessage(t, ctx, bob, "welcome")
	if len(welcome.Peers) != 1 || welcome.Peers[0].PublicKey != firstKey {
		t.Fatalf("welcome peers = %+v", welcome.Peers)
	}
	expectMessage(t, ctx, alice, "peer.upsert")

	control := []byte(`{"type":"candidates.update","endpoint_candidates":[{"address":"192.0.2.1:51820","kind":"stun"},{"address":"192.0.2.1:51820"}]}`)
	if err := alice.Write(ctx, websocket.MessageText, control); err != nil {
		t.Fatal(err)
	}
	expectMessage(t, ctx, alice, "candidates.ack")
	update := expectMessage(t, ctx, bob, "peer.upsert")
	if update.Peer.Endpoint != "192.0.2.1:51820" || len(update.Peer.EndpointCandidates) != 1 {
		t.Fatalf("peer candidates = %+v", update.Peer)
	}
	if err := alice.Write(ctx, websocket.MessageText, []byte(`{"type":"heartbeat"}`)); err != nil {
		t.Fatal(err)
	}
	expectMessage(t, ctx, alice, "heartbeat.ack")

	target, err := hex.DecodeString(secondKey)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte{1, 2, 3}
	if err := alice.Write(ctx, websocket.MessageBinary, append(append([]byte{1}, target...), payload...)); err != nil {
		t.Fatal(err)
	}
	kind, relay, err := bob.Read(ctx)
	if err != nil || kind != websocket.MessageBinary || len(relay) != 33+len(payload) ||
		relay[0] != 1 || hex.EncodeToString(relay[1:33]) != firstKey || !bytes.Equal(relay[33:], payload) {
		t.Fatalf("relay received kind %v, data %x, error %v", kind, relay, err)
	}

	call(t, server, "PATCH", adminPath, "", `{"cidr":"10.88.0.32/28"}`, 401, nil)
	call(t, server, "PATCH", adminPath, "admin", `{"cidr":"10.88.0.42/0x18"}`, 400, nil)
	call(t, server, "PATCH", adminPath, "admin", `{"cidr":"10.88.0.42/28"}`, 200, nil)
	for _, conn := range []*websocket.Conn{alice, bob} {
		if _, _, err := conn.Read(ctx); websocket.CloseStatus(err) != 4010 {
			t.Fatalf("expected subnet-change close status, got %v", err)
		}
	}

	server.Close()
	if err := app.Close(); err != nil {
		t.Fatal(err)
	}
	_, restarted := startTestServer(t, config)
	var snapshot struct {
		Network           network
		Nodes             []publicNode
		ActiveConnections int `json:"active_connections"`
	}
	call(t, restarted, "GET", adminPath, "admin", "", 200, &snapshot)
	if snapshot.Network.CIDR != "10.88.0.32/28" || len(snapshot.Nodes) != 2 || snapshot.ActiveConnections != 0 {
		t.Fatalf("snapshot after restart = %+v", snapshot)
	}
	for _, node := range snapshot.Nodes {
		if node.Online || (node.Address != first.Node.Address && node.Address != second.Node.Address) {
			t.Fatalf("unexpected persisted node = %+v", node)
		}
	}
	first.WebSocketURL = "ws" + strings.TrimPrefix(restarted.URL, "http") + "/v1/networks/" + id + "/connect"
	reconnected := dialDevice(t, ctx, first)
	defer reconnected.CloseNow()
	expectMessage(t, ctx, reconnected, "welcome")
	call(t, restarted, "DELETE", adminPath+"/nodes/"+firstKey, "admin", "", 200, nil)
	if _, _, err := reconnected.Read(ctx); websocket.CloseStatus(err) != 4003 {
		t.Fatalf("expected revoked close status, got %v", err)
	}
	call(t, restarted, "DELETE", adminPath, "admin", "", 200, nil)
	call(t, restarted, "GET", adminPath, "admin", "", 404, nil)
}

func TestLegacyJSONMigration(t *testing.T) {
	config := testConfig(t)
	id := "eac290ac-3b05-467d-aad4-3c007bc0dc4f"
	key := strings.Repeat("ab", 32)
	legacy := filepath.Join(filepath.Dir(config.DataFile), "netscale.json")
	now := timestampNow()
	expiry := timestamp(time.Now().Add(time.Hour))
	meta := storedNetwork{network: network{
		ID: id, Name: "migrated", CIDR: "10.9.0.0/24", CreatedAt: now, UpdatedAt: now,
	}, JoinTokenHash: tokenHash("old-invite")}
	node := storedNode{
		PublicKey: key, NodeName: "old-device", Address: "10.9.0.7/32", DeviceTokenHash: tokenHash("old-device-token"),
		CreatedAt: now, LastSeenAt: now, ExpiresAt: expiry, Online: true,
	}
	pending := pendingDevice{
		DeviceCodeHash: tokenHash("old-device-code"), UserCode: "ABCD-EFGH",
		PublicKey: key, NodeName: node.NodeName, CreatedAt: now, ExpiresAt: expiry,
		Result: &authorization{DeviceToken: "old-device-token", Network: meta.network, Node: node.public()},
	}
	state, err := json.Marshal(map[string]any{
		"version": 1, "rooms": map[string]any{id: map[string]any{
			"meta": meta, "nodes": map[string]storedNode{key: node},
		}},
		"pendingDevices": map[string]pendingDevice{pending.DeviceCodeHash: pending},
		"userCodes":      map[string]string{pending.UserCode: pending.DeviceCodeHash},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacy, state, 0o600); err != nil {
		t.Fatal(err)
	}
	// Explicit legacy DATA_FILE paths also resolve to the sibling database.
	config.DataFile = legacy
	app, server := startTestServer(t, config)
	var imported struct{ Nodes []publicNode }
	call(t, server, "GET", "/v1/admin/networks/"+id, "admin", "", 200, &imported)
	if len(imported.Nodes) != 1 || imported.Nodes[0].Address != "10.9.0.7/32" || imported.Nodes[0].Online {
		t.Fatalf("unexpected migrated nodes: %+v", imported.Nodes)
	}
	var result authorization
	call(t, server, "POST", "/v1/device/token", "", `{"device_code":"old-device-code"}`, 200, &result)
	if result.DeviceToken != "old-device-token" || result.Network.ID != id {
		t.Fatalf("pending authorization was not restored: %+v", result)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	result.WebSocketURL = "ws" + strings.TrimPrefix(server.URL, "http") + "/v1/networks/" + id + "/connect"
	client := dialDevice(t, ctx, result)
	expectMessage(t, ctx, client, "welcome")
	client.CloseNow()
	server.Close()
	if err := app.Close(); err != nil {
		t.Fatal(err)
	}

	_, restarted := startTestServer(t, config)
	call(t, restarted, "POST", "/v1/device/token", "", `{"device_code":"old-device-code"}`, 400, nil)
	if payload, err := os.ReadFile(legacy); err != nil || !bytes.Equal(state, payload) {
		t.Fatalf("legacy JSON changed during import, read error %v", err)
	}
	payload, err := os.ReadFile(filepath.Join(filepath.Dir(legacy), "netscale.db"))
	if err != nil || !bytes.HasPrefix(payload, []byte("SQLite format 3\x00")) {
		t.Fatalf("SQLite database header missing, read error %v", err)
	}
}

func testConfig(t *testing.T) Config {
	t.Helper()
	config := ConfigFromEnv()
	config.AdminToken = "admin"
	config.PublicURL = ""
	config.DataFile = filepath.Join(t.TempDir(), "netscale.db")
	config.lease = 90 * time.Second
	return config
}

func startTestServer(t *testing.T, config Config) (*Server, *httptest.Server) {
	t.Helper()
	app, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })
	server := httptest.NewServer(app)
	t.Cleanup(server.Close)
	return app, server
}

func call(t *testing.T, server *httptest.Server, method, path, bearer, body string, status int, output any) string {
	t.Helper()
	request, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		request.Header.Set("Authorization", "Bearer "+bearer)
	}
	if path == "/v1/device/authorize" {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != status {
		t.Fatalf("%s %s: status %d, expected %d, error %v, body %s", method, path, response.StatusCode, status, err, data)
	}
	if output != nil {
		if err := json.Unmarshal(data, output); err != nil {
			t.Fatalf("decode %s: %v", data, err)
		}
	}
	return string(data)
}

func enroll(t *testing.T, server *httptest.Server, key, invite string) authorization {
	t.Helper()
	var device struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
	}
	call(t, server, "POST", "/v1/device/start", "", `{"public_key":"`+key+`","node_name":"<Device>"}`, 200, &device)
	page := call(t, server, "GET", "/activate?user_code="+device.UserCode, "", "", 200, nil)
	if !strings.Contains(page, "&lt;Device&gt;") || !strings.Contains(page, `name="invite_code"`) {
		t.Fatalf("missing approval form or escaped name: %s", page)
	}
	poll := `{"device_code":"` + device.DeviceCode + `"}`
	call(t, server, "POST", "/v1/device/token", "", poll, 202, nil)
	form := url.Values{"user_code": {device.UserCode}, "invite_code": {invite}}
	call(t, server, "POST", "/v1/device/authorize", "", form.Encode(), 200, nil)
	var approved authorization
	call(t, server, "POST", "/v1/device/token", "", poll, 200, &approved)
	call(t, server, "POST", "/v1/device/token", "", poll, 400, nil)
	return approved
}

func dialDevice(t *testing.T, ctx context.Context, auth authorization) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.Dial(ctx, auth.WebSocketURL+"?public_key="+auth.Node.PublicKey, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + auth.DeviceToken}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return conn
}

type controlMessage struct {
	Type  string
	Peer  publicNode
	Peers []publicNode
}

func expectMessage(t *testing.T, ctx context.Context, conn *websocket.Conn, expected string) controlMessage {
	t.Helper()
	kind, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var message controlMessage
	if err := json.Unmarshal(data, &message); err != nil || kind != websocket.MessageText || message.Type != expected {
		t.Fatalf("expected %q, got %s (%v)", expected, data, err)
	}
	return message
}
