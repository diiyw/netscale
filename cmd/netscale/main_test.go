package main

import (
	"strings"
	"testing"
)

func TestRunRejectsUnknownCommand(t *testing.T) {
	err := run([]string{"unknown"})
	if err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Fatalf("expected unknown command error, got %v", err)
	}
}

func TestUsageIncludesCommands(t *testing.T) {
	text := usage()
	if !strings.Contains(text, "netscale up") || strings.Contains(text, "netscale run") {
		t.Fatalf("usage is missing commands: %q", text)
	}
}
