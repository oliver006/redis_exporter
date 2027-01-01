package log

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var started = time.Now()

var levels = map[slog.Level]struct{ name, prefix string }{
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
	level := levels[r.Level]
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

	msg := r.Message
	if msg != "" {
		if !unquoted.MatchString(msg) {
			msg = strconv.Quote(msg)
		}
		msg = " msg=" + msg
	}
	_, err := fmt.Fprintf(h.out, "time=%q level=%s%s\n", timestamp, level.name, msg)
	return err
}
