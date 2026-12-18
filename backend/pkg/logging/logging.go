// Package logging centralizes the structured logger configuration shared by the
// API and worker binaries so both emit identical JSON lines and honor LOG_LEVEL.
package logging

import (
	"log/slog"
	"os"
	"strconv"
	"strings"
)

// ParseLevel maps a LOG_LEVEL value to a slog.Level. Unset, empty, or unrecognized
// values default to Info; a numeric value is treated as a slog level offset, so
// "0" is Info and "-4" is Debug.
func ParseLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "info":
		return slog.LevelInfo
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	}
	if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
		return slog.Level(n)
	}
	return slog.LevelInfo
}

// NewJSON builds the stdout JSON logger every binary installs as slog.Default.
func NewJSON(level string) *slog.Logger {
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: ParseLevel(level),
	}))
}
