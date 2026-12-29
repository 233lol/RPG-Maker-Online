package config

import (
	"io"
	"log"
	"log/slog"
	"os"
	"strings"
)

func normalizeLogFormat(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "json":
		return "json"
	default:
		return "text"
	}
}

func normalizeLogLevel(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return "debug"
	case "warn", "warning":
		return "warn"
	case "error":
		return "error"
	default:
		return "info"
	}
}

func parseLogLevel(s string) slog.Level {
	switch normalizeLogLevel(s) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func NewLogHandler(cfg Config, w io.Writer) slog.Handler {
	opts := &slog.HandlerOptions{Level: parseLogLevel(cfg.LogLevel)}
	if normalizeLogFormat(cfg.LogFormat) == "json" {
		return slog.NewJSONHandler(w, opts)
	}
	return slog.NewTextHandler(w, opts)
}

// ConfigureLogging installs the structured logger and routes legacy log.Printf
// calls through the same handler so every line shares one output format.
func ConfigureLogging(cfg Config) {
	handler := NewLogHandler(cfg, os.Stderr)
	slog.SetDefault(slog.New(handler))
	log.SetFlags(0)
	log.SetOutput(slog.NewLogLogger(handler, slog.LevelInfo).Writer())
}
