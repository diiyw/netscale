package controlserver

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxBodyBytes = 64 * 1024
	timeFormat   = "2006-01-02T15:04:05.000Z"
)

var (
	networkIDPattern = regexp.MustCompile(`^[0-9a-f-]{36}$`)
	publicKeyPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type Config struct {
	Address     string
	DataFile    string
	PublicURL   string
	AdminToken  string
	STUNServers []string

	settings       runtimeSettings
	lease          time.Duration
	maxRelayPacket int
	maxRelayPerMin int
}

func ConfigFromEnv() Config {
	value := func(key, fallback string) string {
		if v, ok := os.LookupEnv(key); ok {
			return v
		}
		return fallback
	}
	positive := func(key string, fallback int) int {
		n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key)))
		if err != nil || n <= 0 {
			return fallback
		}
		return n
	}
	stunServers := []string{}
	for server := range strings.SplitSeq(value("STUN_SERVERS", "stun.l.google.com:19302"), ",") {
		if server = strings.TrimSpace(server); server != "" {
			stunServers = append(stunServers, server)
		}
	}

	return Config{
		Address:     net.JoinHostPort(value("HOST", "0.0.0.0"), strconv.Itoa(positive("PORT", 8787))),
		DataFile:    value("DATA_FILE", "./data/netscale.db"),
		PublicURL:   strings.TrimSpace(os.Getenv("PUBLIC_URL")),
		AdminToken:  strings.TrimSpace(os.Getenv("ADMIN_TOKEN")),
		STUNServers: stunServers,
		settings: runtimeSettings{
			InterfaceName:       strings.TrimSpace(os.Getenv("DEFAULT_INTERFACE")),
			ListenPort:          positive("LISTEN_PORT", 51820),
			MTU:                 positive("MTU", 1420),
			PersistentKeepalive: positive("KEEPALIVE_SECONDS", 25),
		},
		lease:          time.Duration(positive("LEASE_SECONDS", 90)) * time.Second,
		maxRelayPacket: positive("MAX_RELAY_PACKET_BYTES", 65535),
		maxRelayPerMin: positive("MAX_RELAY_BYTES_PER_MINUTE", 64*1024*1024),
	}
}

type Server struct {
	config    Config
	db        *sql.DB
	publicURL *url.URL
	handler   http.Handler

	mu       sync.Mutex // Serializes database changes with their corresponding session events.
	sessions map[string]map[string]*session
	closed   bool
}

func New(config Config) (*Server, error) {
	if config.settings.InterfaceName == "" {
		config.settings.InterfaceName = "netscale0"
	}
	var publicURL *url.URL
	if config.PublicURL != "" {
		parsed, err := url.Parse(config.PublicURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
			return nil, errors.New("PUBLIC_URL must be an absolute HTTP or HTTPS URL")
		}
		publicURL = &url.URL{Scheme: parsed.Scheme, Host: parsed.Host}
	}
	if config.DataFile == "" {
		return nil, errors.New("DATA_FILE must name a database file")
	}

	db, err := openDatabase(config.DataFile)
	if err != nil {
		return nil, fmt.Errorf("open control service data: %w", err)
	}
	server := &Server{
		config: config, db: db, publicURL: publicURL,
		sessions: make(map[string]map[string]*session),
	}
	mux := http.NewServeMux()
	mux.Handle("GET /{$}", endpoint(server.health))
	mux.Handle("GET /v1/health", endpoint(server.health))
	mux.Handle("POST /v1/device/start", endpoint(server.startDevice))
	mux.Handle("POST /v1/device/token", endpoint(server.pollDevice))
	mux.HandleFunc("GET /activate", server.showAuthorization)
	mux.HandleFunc("POST /v1/device/authorize", server.approveDevice)
	mux.Handle("GET /v1/admin/networks", server.admin(server.listNetworks))
	mux.Handle("POST /v1/admin/networks", server.admin(server.createNetwork))
	mux.Handle("GET /v1/admin/networks/{id}", server.admin(server.networkSnapshot))
	mux.Handle("PATCH /v1/admin/networks/{id}", server.admin(server.changeSubnet))
	mux.Handle("DELETE /v1/admin/networks/{id}", server.admin(server.deleteNetwork))
	mux.Handle("POST /v1/admin/networks/{id}/rotate-join-token", server.admin(server.rotateJoinToken))
	mux.Handle("DELETE /v1/admin/networks/{id}/nodes/{key}", server.admin(server.revokeNode))
	mux.Handle("GET /v1/networks/{id}/connect", endpoint(server.connect))
	mux.Handle("/", endpoint(func(http.ResponseWriter, *http.Request) error {
		return requestError(http.StatusNotFound, "route not found")
	}))
	server.handler = mux
	return server, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

func (s *Server) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	for id := range s.sessions {
		s.closeRoom(id, 1001, "server shutting down")
	}
	return s.db.Close()
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) error {
	response := map[string]any{"service": "netscale-dashboard", "api_version": "v1", "status": "ok"}
	if r.URL.Path == "/v1/health" {
		response["stun_servers"] = s.config.STUNServers
	}
	writeJSON(w, 200, response)
	return nil
}

type httpError struct {
	status  int
	message string
}

func (err *httpError) Error() string { return err.message }

func requestError(status int, message string) error {
	return &httpError{status: status, message: message}
}

func responseError(err error) (int, string) {
	var clientErr *httpError
	if errors.As(err, &clientErr) {
		return clientErr.status, clientErr.message
	}
	log.Printf("control service: %v", err)
	return 500, "internal server error"
}

type endpoint func(http.ResponseWriter, *http.Request) error

func (handler endpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := handler(w, r); err != nil {
		status, message := responseError(err)
		writeJSON(w, status, map[string]string{"error": message})
	}
}

func (s *Server) admin(handler endpoint) endpoint {
	return func(w http.ResponseWriter, r *http.Request) error {
		if s.config.AdminToken == "" {
			return requestError(503, "ADMIN_TOKEN secret is not configured")
		}
		if !secureEqual(bearerToken(r), s.config.AdminToken) {
			return requestError(401, "invalid administrator token")
		}
		if id := r.PathValue("id"); id != "" && !networkIDPattern.MatchString(id) {
			return requestError(404, "route not found")
		}
		return handler(w, r)
	}
}

func readJSON(w http.ResponseWriter, r *http.Request, output any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	err := decoder.Decode(output)
	if err == nil {
		err = decoder.Decode(new(any))
		if errors.Is(err, io.EOF) {
			return nil
		}
	}
	var sizeErr *http.MaxBytesError
	if errors.As(err, &sizeErr) {
		return requestError(413, "request body is too large")
	}
	return requestError(400, "request body must be valid JSON")
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeOK(w http.ResponseWriter) {
	writeJSON(w, 200, map[string]string{"status": "ok"})
}

func (s *Server) externalURL(r *http.Request) url.URL {
	if s.publicURL != nil {
		return *s.publicURL
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(firstHeader(r.Header.Get("X-Forwarded-Proto")), "https") {
		scheme = "https"
	}
	host := firstHeader(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = r.Host
	}
	return url.URL{Scheme: scheme, Host: host}
}

func firstHeader(value string) string {
	first, _, _ := strings.Cut(value, ",")
	return strings.TrimSpace(first)
}

func (s *Server) connectURL(r *http.Request, networkID string) string {
	address := s.externalURL(r)
	if address.Scheme == "https" {
		address.Scheme = "wss"
	} else {
		address.Scheme = "ws"
	}
	address.Path = "/v1/networks/" + networkID + "/connect"
	return address.String()
}

func bearerToken(r *http.Request) string {
	value := strings.TrimSpace(r.Header.Get("Authorization"))
	prefix, token, ok := strings.Cut(value, " ")
	if !ok || !strings.EqualFold(prefix, "bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

func secureEqual(left, right string) bool {
	return subtle.ConstantTimeCompare([]byte(left), []byte(right)) == 1
}

func tokenHash(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

func randomToken() string {
	var data [32]byte
	rand.Read(data[:])
	return base64.RawURLEncoding.EncodeToString(data[:])
}

func timestamp(t time.Time) string { return t.UTC().Format(timeFormat) }

func timestampNow() string { return timestamp(time.Now()) }
