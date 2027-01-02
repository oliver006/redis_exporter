package log

import (
	"bytes"
	"encoding/json"
	"flag"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestAddress(t *testing.T) {
	for _, tt := range []struct{ addr, want string }{
		{"localhost:6379", "localhost:6379"},
		{"unix:///tmp/redis@1.sock", "unix:///tmp/redis@1.sock"},
		{"/tmp/redis@1.sock", "/tmp/redis@1.sock"},
		{"rediss://user:pass@[::1]:6379/3", "rediss://[::1]:6379/3"},
		{"redis://pass@host:6379", "redis://host:6379"},
		{"redis://:pass@host:6379/0?password=pass#pass", "redis://host:6379/0"},
		{"user:pass@host:6379", "host:6379"},
		{"redis://:pass%zz@host", "<redacted>"},
		{"redis://pass/wd@host", "<redacted>"},
	} {
		if got := Address(tt.addr).String(); got != tt.want {
			t.Errorf("Address(%q) = %q, want %q", tt.addr, got, tt.want)
		}
	}
}

func TestParseLevel(t *testing.T) {
	for _, tt := range []struct {
		input string
		want  slog.Level
		ok    bool
	}{
		{"debug", slog.LevelDebug, true},
		{"DEBUG", slog.LevelDebug, true},
		{"info", slog.LevelInfo, true},
		{"INFO", slog.LevelInfo, true},
		{"warn", slog.LevelWarn, true},
		{"WARN", slog.LevelWarn, true},
		{"warning", slog.LevelWarn, true},
		{"WARNING", slog.LevelWarn, true},
		{"WaRnInG", slog.LevelWarn, true},
		{"error", slog.LevelError, true},
		{"ERROR", slog.LevelError, true},
		{"invalid", slog.LevelInfo, false},
		{"debug+1", slog.LevelInfo, false},
		{"", slog.LevelInfo, false},
	} {
		got, ok := ParseLevel(tt.input)
		if got != tt.want || ok != tt.ok {
			t.Errorf("ParseLevel(%q) = (%v, %t), want (%v, %t)", tt.input, got, ok, tt.want, tt.ok)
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
	if DebugEnabled() {
		t.Error("debug enabled at info level")
	}
	var value countedStringer
	Debugf("value=%s", &value)
	if value.calls != 0 || buf.Len() != 0 {
		t.Errorf("disabled message formatted %d times, output %q", value.calls, buf.String())
	}
}

func TestFormattedLogging(t *testing.T) {
	var buf bytes.Buffer
	t.Cleanup(Configure(&buf, slog.LevelInfo, "txt"))
	Debugf("filtered")
	Infof("port %d", 6379)
	Warnf("retry %d", 2)
	Errorf("dial %s", "failed")

	want := []string{
		`level=info msg="port 6379"`,
		`level=warning msg="retry 2"`,
		`level=error msg="dial failed"`,
	}
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != len(want) {
		t.Fatalf("got %d lines, want %d: %q", len(lines), len(want), lines)
	}
	for i, line := range lines {
		_, got, _ := strings.Cut(line, " ")
		if got != want[i] {
			t.Errorf("line %d: got %q, want %q", i, got, want[i])
		}
	}
}

func TestFatalf(t *testing.T) {
	if flag.Arg(0) == "fatal" {
		Configure(os.Stderr, slog.LevelError, "json")
		Fatalf("bad port %d", -1)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestFatalf$", "--", "fatal")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
		t.Fatalf("want exit status 1, got %v", err)
	}
	var entry struct{ Level, Msg string }
	if err := json.Unmarshal(stderr.Bytes(), &entry); err != nil || entry.Level != "fatal" || entry.Msg != "bad port -1" {
		t.Fatalf("unexpected fatal log: %q", stderr.String())
	}
}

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
		{"binary", slog.LevelInfo, false, "100%\x00\xff",
			`time="2026-04-05T06:07:08-07:00" level=info msg="100%\x00\xff"`},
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
