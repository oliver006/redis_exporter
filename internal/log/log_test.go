package log

import (
	"bytes"
	"log/slog"
	"testing"
)

func TestParseLevel(t *testing.T) {
	for _, tt := range []struct {
		input     string
		want      slog.Level
		wantError bool
	}{
		{"debug", slog.LevelDebug, false},
		{"DEBUG", slog.LevelDebug, false},
		{"info", slog.LevelInfo, false},
		{"INFO", slog.LevelInfo, false},
		{"warn", slog.LevelWarn, false},
		{"WARN", slog.LevelWarn, false},
		{"warning", slog.LevelWarn, false},
		{"WARNING", slog.LevelWarn, false},
		{"error", slog.LevelError, false},
		{"ERROR", slog.LevelError, false},
		{"invalid", slog.LevelInfo, true},
		{"", slog.LevelInfo, true},
	} {
		got, err := ParseLevel(tt.input)
		if got != tt.want || (err != nil) != tt.wantError {
			t.Errorf("ParseLevel(%q) = %v, %v, want %v, error = %v", tt.input, got, err, tt.want, tt.wantError)
		}
	}
}

type countedStringer struct{ calls int }

func (s *countedStringer) String() string {
	s.calls++
	return "formatted"
}

func TestDisabledDebugSkipsFormatting(t *testing.T) {
	var buf bytes.Buffer
	t.Cleanup(Configure(&buf, slog.LevelInfo, "txt"))
	var value countedStringer
	Debugf("value=%s", &value)
	if value.calls != 0 || buf.Len() != 0 {
		t.Errorf("disabled message formatted %d times, output %q", value.calls, buf.String())
	}
}
