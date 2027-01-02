// Package log provides the exporter's printf-style logging on top of slog.
package log

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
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

var inputLevels = map[string]slog.Level{
	"DEBUG":   slog.LevelDebug,
	"INFO":    slog.LevelInfo,
	"WARN":    slog.LevelWarn,
	"WARNING": slog.LevelWarn,
	"ERROR":   slog.LevelError,
}

// ParseLevel returns the configured level and whether it was recognized.
// Unknown names default to info, the zero value of slog.Level.
func ParseLevel(name string) (slog.Level, bool) {
	level, ok := inputLevels[strings.ToUpper(name)]
	return level, ok
}

// Address omits URL credentials, including passwords written as the username.
type Address string

func (a Address) String() string {
	raw := string(a)
	bare := !strings.Contains(raw, "://")
	if bare {
		raw = "redis://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Host != "" && u.User == nil && strings.Contains(raw, "@")) {
		return "<redacted>"
	}
	if u.User == nil && u.RawQuery == "" && u.Fragment == "" {
		return string(a)
	}
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	if bare {
		return strings.TrimPrefix(u.String(), "redis://")
	}
	return u.String()
}

// DebugEnabled reports whether to prepare expensive debug messages.
func DebugEnabled() bool { return current.Load().Enabled(context.Background(), slog.LevelDebug) }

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

var started = time.Now()

var outputLevels = map[slog.Level]struct{ name, prefix string }{
	slog.LevelDebug: {"debug", "\x1b[2;36mDEBU\x1b[0m"},
	slog.LevelInfo:  {"info", "\x1b[36mINFO\x1b[0m"},
	slog.LevelWarn:  {"warning", "\x1b[33mWARN\x1b[0m"},
	slog.LevelError: {"error", "\x1b[31mERRO\x1b[0m"},
	levelFatal:      {"fatal", "\x1b[31mFATA\x1b[0m"},
}

var unquoted = regexp.MustCompile(`^[a-zA-Z0-9_./@^+-]+$`)

// handler preserves the exporter's historical text, terminal and JSON formats.
// The private logger only receives formatted messages, without attributes or groups.
type handler struct {
	mu       sync.Mutex
	out      io.Writer
	level    slog.Level
	json     bool
	terminal bool
}

func (h *handler) Enabled(_ context.Context, level slog.Level) bool { return level >= h.level }
func (h *handler) WithAttrs([]slog.Attr) slog.Handler               { return h }
func (h *handler) WithGroup(string) slog.Handler                    { return h }

func (h *handler) Handle(_ context.Context, r slog.Record) error {
	level := outputLevels[r.Level]
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.terminal {
		elapsed := int(r.Time.Sub(started) / time.Second)
		_, err := fmt.Fprintf(h.out, "%s[%04d] %-44s \n", level.prefix, elapsed, strings.TrimSuffix(r.Message, "\n"))
		return err
	}

	timestamp := r.Time.Format(time.RFC3339)
	if h.json {
		return json.NewEncoder(h.out).Encode(struct {
			Level string `json:"level"`
			Msg   string `json:"msg"`
			Time  string `json:"time"`
		}{level.name, r.Message, timestamp})
	}

	const header = "time=%q level=%s"
	if r.Message == "" {
		_, err := fmt.Fprintf(h.out, header+"\n", timestamp, level.name)
		return err
	}
	format := header + " msg=%q\n"
	if unquoted.MatchString(r.Message) {
		format = header + " msg=%s\n"
	}
	_, err := fmt.Fprintf(h.out, format, timestamp, level.name, r.Message)
	return err
}
