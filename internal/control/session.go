package control

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/zhuoh/netscale/internal/state"
)

const relayHeaderBytes = 33

var ErrDeviceUnauthorized = errors.New("device authorization is no longer valid")

type Session struct {
	conn      *websocket.Conn
	writeMu   sync.Mutex
	events    chan Event
	relay     chan RelayPacket
	done      chan error
	closeOnce sync.Once
	cancel    context.CancelFunc
}

func Dial(ctx context.Context, profile *state.Profile, candidates []EndpointCandidate) (*Session, Welcome, error) {
	websocketURL, err := url.Parse(profile.WebSocketURL)
	if err != nil {
		return nil, Welcome{}, fmt.Errorf("parse websocket URL: %w", err)
	}
	query := websocketURL.Query()
	query.Set("public_key", profile.Node.PublicKey)
	websocketURL.RawQuery = query.Encode()

	dialCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, response, err := websocket.Dial(dialCtx, websocketURL.String(), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + profile.DeviceToken}},
	})
	if err != nil {
		if response != nil && response.StatusCode == http.StatusUnauthorized {
			return nil, Welcome{}, ErrDeviceUnauthorized
		}
		return nil, Welcome{}, fmt.Errorf("connect control websocket: %w", err)
	}
	conn.SetReadLimit(128 * 1024)

	messageType, payload, err := conn.Read(dialCtx)
	if err != nil {
		conn.CloseNow()
		return nil, Welcome{}, fmt.Errorf("read control welcome: %w", err)
	}
	if messageType != websocket.MessageText {
		conn.CloseNow()
		return nil, Welcome{}, fmt.Errorf("control websocket returned a non-text welcome")
	}
	var welcome Welcome
	if err := json.Unmarshal(payload, &welcome); err != nil || welcome.Type != "welcome" {
		conn.CloseNow()
		return nil, Welcome{}, fmt.Errorf("decode control welcome: %w", err)
	}

	sessionCtx, sessionCancel := context.WithCancel(ctx)
	session := &Session{
		conn:   conn,
		events: make(chan Event, 64),
		relay:  make(chan RelayPacket, 256),
		done:   make(chan error, 1),
		cancel: sessionCancel,
	}
	if err := session.writeJSON(sessionCtx, map[string]any{
		"type":                "candidates.update",
		"endpoint_candidates": candidates,
	}); err != nil {
		session.Close()
		return nil, Welcome{}, fmt.Errorf("publish endpoint candidates: %w", err)
	}
	go session.readLoop(sessionCtx)
	go session.heartbeatLoop(sessionCtx, welcome.LeaseSeconds)
	return session, welcome, nil
}

func (s *Session) Events() <-chan Event {
	return s.events
}

func (s *Session) RelayPackets() <-chan RelayPacket {
	return s.relay
}

func (s *Session) Done() <-chan error {
	return s.done
}

func (s *Session) SendRelay(targetPublicKey string, payload []byte) error {
	target, err := hex.DecodeString(targetPublicKey)
	if err != nil || len(target) != 32 {
		return fmt.Errorf("invalid relay target public key")
	}
	frame := make([]byte, relayHeaderBytes+len(payload))
	frame[0] = 1
	copy(frame[1:relayHeaderBytes], target)
	copy(frame[relayHeaderBytes:], payload)
	return s.write(context.Background(), websocket.MessageBinary, frame)
}

func (s *Session) Close() {
	s.closeOnce.Do(func() {
		s.cancel()
		_ = s.conn.Close(websocket.StatusNormalClosure, "client stopped")
	})
}

func (s *Session) readLoop(ctx context.Context) {
	defer close(s.events)
	defer close(s.relay)
	for {
		messageType, payload, err := s.conn.Read(ctx)
		if err != nil {
			if ctx.Err() != nil || websocket.CloseStatus(err) == websocket.StatusNormalClosure {
				err = nil
			}
			s.done <- err
			close(s.done)
			return
		}
		switch messageType {
		case websocket.MessageText:
			s.handleText(payload)
		case websocket.MessageBinary:
			s.handleRelay(payload)
		}
	}
}

func (s *Session) handleText(payload []byte) {
	var envelope struct {
		Type      string    `json:"type"`
		Peer      PeerLease `json:"peer"`
		PublicKey string    `json:"public_key"`
		Error     string    `json:"error"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return
	}
	switch envelope.Type {
	case "peer.upsert":
		s.events <- Event{Type: envelope.Type, Peer: envelope.Peer}
	case "peer.offline", "peer.removed":
		s.events <- Event{Type: envelope.Type, PublicKey: envelope.PublicKey}
	case "error":
		s.events <- Event{Type: envelope.Type, Error: envelope.Error}
	}
}

func (s *Session) handleRelay(frame []byte) {
	if len(frame) <= relayHeaderBytes || frame[0] != 1 {
		return
	}
	packet := RelayPacket{
		SourcePublicKey: hex.EncodeToString(frame[1:relayHeaderBytes]),
		Payload:         append([]byte(nil), frame[relayHeaderBytes:]...),
	}
	select {
	case s.relay <- packet:
	default:
	}
}

func (s *Session) heartbeatLoop(ctx context.Context, leaseSeconds int) {
	ticker := time.NewTicker(heartbeatInterval(leaseSeconds))
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.writeJSON(ctx, map[string]string{"type": "heartbeat"}); err != nil {
				s.conn.CloseNow()
				return
			}
		}
	}
}

func heartbeatInterval(leaseSeconds int) time.Duration {
	interval := time.Duration(leaseSeconds) * time.Second / 2
	if interval <= 0 {
		return 10 * time.Second
	}
	return interval
}

func (s *Session) writeJSON(ctx context.Context, value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return s.write(ctx, websocket.MessageText, payload)
}

func (s *Session) write(ctx context.Context, messageType websocket.MessageType, payload []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	writeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := s.conn.Write(writeCtx, messageType, payload); err != nil {
		if errors.Is(err, context.Canceled) && ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	return nil
}
