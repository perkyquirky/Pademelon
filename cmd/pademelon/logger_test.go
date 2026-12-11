package main

import (
	"context"
	"log/slog"
	"testing"
)

// TestNewLoggerIgnoresCase checks that DEBUG and debug are the same. Before,
// -log-level=DEBUG stopped the container at startup.
func TestNewLoggerIgnoresCase(t *testing.T) {
	for _, level := range []string{"debug", "DEBUG", " Debug "} {
		log, err := newLogger(level, "TEXT")
		if err != nil {
			t.Fatalf("newLogger(%q): %v", level, err)
		}
		if !log.Enabled(context.Background(), slog.LevelDebug) {
			t.Errorf("newLogger(%q) does not log at debug level", level)
		}
	}
	if _, err := newLogger("verbose", "text"); err == nil {
		t.Error("newLogger(verbose) = nil error, want an error")
	}
	if _, err := newLogger("info", "yaml"); err == nil {
		t.Error("newLogger(format yaml) = nil error, want an error")
	}
}

// TestFlagOrEnv checks the order: the flag on the command line, then the
// environment variable, then the default of the flag. The test command
// line sets no -log-level flag, so the environment decides.
func TestFlagOrEnv(t *testing.T) {
	t.Setenv("PADAMELON_LOG_LEVEL", "")
	if got := flagOrEnv("log-level", "info", "PADAMELON_LOG_LEVEL"); got != "info" {
		t.Errorf("no env: got %q, want info", got)
	}
	t.Setenv("PADAMELON_LOG_LEVEL", " debug ")
	if got := flagOrEnv("log-level", "info", "PADAMELON_LOG_LEVEL"); got != "debug" {
		t.Errorf("env debug: got %q, want debug", got)
	}
}
