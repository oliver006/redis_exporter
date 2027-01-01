package log

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// Compare the complete lines, including quoting, field order and timestamp precision.
func TestLogOutput(t *testing.T) {
	now := time.Date(2026, 4, 5, 6, 7, 8, 123456789, time.FixedZone("test", -7*60*60))
	tests := []struct {
		name    string
		level   slog.Level
		json    bool
		message string
		want    string
	}{
		{"unquoted", slog.LevelInfo, false, "a-Z_1./@^+",
			`time="2026-04-05T06:07:08-07:00" level=info msg=a-Z_1./@^+`},
		{"quoted", slog.LevelDebug, false, "key=\"hello\"\nπ\t",
			`time="2026-04-05T06:07:08-07:00" level=debug msg="key=\"hello\"\nπ\t"`},
		{"warning", slog.LevelWarn, false, "redis://localhost:6379",
			`time="2026-04-05T06:07:08-07:00" level=warning msg="redis://localhost:6379"`},
		{"empty", slog.LevelError, false, "",
			`time="2026-04-05T06:07:08-07:00" level=error`},
		{"fatal", levelFatal, false, "invalid timeout",
			`time="2026-04-05T06:07:08-07:00" level=fatal msg="invalid timeout"`},
		{"json", slog.LevelWarn, true, "key=\"<x>&π\"\n",
			`{"level":"warning","msg":"key=\"\u003cx\u003e\u0026π\"\n","time":"2026-04-05T06:07:08-07:00"}`},
		{"empty json", levelFatal, true, "",
			`{"level":"fatal","msg":"","time":"2026-04-05T06:07:08-07:00"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			h := handler{out: &buf, json: tt.json}
			if err := h.Handle(t.Context(), slog.NewRecord(now, tt.level, tt.message, 0)); err != nil {
				t.Fatal(err)
			}
			if got := buf.String(); got != tt.want+"\n" {
				t.Errorf("got %q, want %q", got, tt.want+"\n")
			}
		})
	}
}

func TestTerminalOutput(t *testing.T) {
	var buf bytes.Buffer
	h := handler{out: &buf, terminal: true}
	record := slog.NewRecord(started.Add(12*time.Second), slog.LevelDebug, "test\n", 0)
	if err := h.Handle(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	want := "\x1b[2;36mDEBU\x1b[0m[0012] test" + strings.Repeat(" ", 41) + "\n"
	if buf.String() != want {
		t.Errorf("got %q, want %q", buf.String(), want)
	}
}
