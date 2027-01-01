// Package log provides the exporter's printf-style logging on top of slog.
package log

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
)

const levelFatal = slog.LevelError + 4

// Keep the exporter's logger independent of the application's default logger.
var current atomic.Pointer[slog.Logger]

func init() {
	Configure(os.Stderr, slog.LevelInfo, "txt")
}

// Configure sets the output and returns a function to restore the previous logger.
func Configure(out io.Writer, level slog.Level, format string) func() {
	h := &handler{out: out, level: level, json: format == "json"}
	if f, ok := out.(*os.File); ok && !h.json {
		info, err := f.Stat()
		h.terminal = err == nil && info.Mode()&os.ModeCharDevice != 0
	}
	previous := current.Swap(slog.New(h))
	return func() { current.Store(previous) }
}

// ParseLevel accepts the exporter log levels and falls back to info on invalid input.
func ParseLevel(level string) (slog.Level, error) {
	switch strings.ToUpper(level) {
	case "DEBUG":
		return slog.LevelDebug, nil
	case "INFO":
		return slog.LevelInfo, nil
	case "WARN", "WARNING":
		return slog.LevelWarn, nil
	case "ERROR":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("invalid log level: %s", level)
	}
}

func logf(level slog.Level, format string, args ...any) {
	logger := current.Load()
	ctx := context.Background()
	if logger.Enabled(ctx, level) {
		logger.Log(ctx, level, fmt.Sprintf(format, args...))
	}
}

func Debugf(format string, args ...any) { logf(slog.LevelDebug, format, args...) }
func Infof(format string, args ...any)  { logf(slog.LevelInfo, format, args...) }
func Warnf(format string, args ...any)  { logf(slog.LevelWarn, format, args...) }
func Errorf(format string, args ...any) { logf(slog.LevelError, format, args...) }

func Fatalf(format string, args ...any) {
	logf(levelFatal, format, args...)
	os.Exit(1)
}
