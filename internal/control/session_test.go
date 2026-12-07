package control

import (
	"testing"
	"time"
)

func TestHeartbeatInterval(t *testing.T) {
	for lease, want := range map[int]time.Duration{
		1: 500 * time.Millisecond, 90: 45 * time.Second, 0: 10 * time.Second,
	} {
		if got := heartbeatInterval(lease); got != want {
			t.Errorf("heartbeatInterval(%d) = %v, want %v", lease, got, want)
		}
	}
}
