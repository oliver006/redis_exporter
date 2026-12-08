package exporter

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gomodule/redigo/redis"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

func TestSlowLog(t *testing.T) {
	e := getTestExporter(t)

	chM := make(chan prometheus.Metric)
	go func() {
		e.Collect(chM)
		close(chM)
	}()

	oldSlowLogID := float64(0)

	for m := range chM {
		switch m := m.(type) {
		case prometheus.Gauge:
			if strings.Contains(m.Desc().String(), "slowlog_last_id") {
				got := &dto.Metric{}
				m.Write(got)

				oldSlowLogID = got.GetGauge().GetValue()
			}
		}
	}

	setupSlowLog(t, os.Getenv("TEST_REDIS_URI"))
	defer resetSlowLog(t, os.Getenv("TEST_REDIS_URI"))

	chM = make(chan prometheus.Metric)
	go func() {
		e.Collect(chM)
		close(chM)
	}()

	for m := range chM {
		switch m := m.(type) {
		case prometheus.Gauge:
			if strings.Contains(m.Desc().String(), "slowlog_last_id") {
				got := &dto.Metric{}
				m.Write(got)

				val := got.GetGauge().GetValue()

				if oldSlowLogID > val {
					t.Errorf("no new slowlogs found")
				}
			}
			if strings.Contains(m.Desc().String(), "slowlog_length") {
				got := &dto.Metric{}
				m.Write(got)

				val := got.GetGauge().GetValue()
				if val == 0 {
					t.Errorf("slowlog length is zero")
				}
			}
		}
	}

	resetSlowLog(t, os.Getenv("TEST_REDIS_URI"))

	chM = make(chan prometheus.Metric)
	go func() {
		e.Collect(chM)
		close(chM)
	}()

	for m := range chM {
		switch m := m.(type) {
		case prometheus.Gauge:
			if strings.Contains(m.Desc().String(), "slowlog_length") {
				got := &dto.Metric{}
				m.Write(got)

				val := got.GetGauge().GetValue()
				if val != 0 {
					t.Errorf("Slowlog was not reset")
				}
			}
		}
	}
}

func TestExcludeSlowlogAndCommandlogMetrics(t *testing.T) {
	addr := os.Getenv("TEST_VALKEY9_URI")
	if addr == "" {
		t.Skipf("TEST_VALKEY9_URI not set - skipping")
	}

	slowlogCommands := []string{"slowlog|len", "slowlog|get"}
	slowlogMetrics := []string{"slowlog_length", "slowlog_last_id", "last_slow_execution_duration_seconds"}
	commandlogCommands := []string{"command|info", "commandlog|len"}
	commandlogMetrics := []string{"commandlog_slow_length", "commandlog_execution_slower_than"}

	for _, tst := range []struct {
		name              string
		excludeSlowlog    bool
		excludeCommandlog bool
	}{
		{name: "none excluded"},
		{name: "slowlog excluded", excludeSlowlog: true},
		{name: "commandlog excluded", excludeCommandlog: true},
		{name: "both excluded", excludeSlowlog: true, excludeCommandlog: true},
	} {
		t.Run(tst.name, func(t *testing.T) {
			e := getTestExporterWithAddrAndOptions(addr, Options{
				Namespace:                "test",
				ExcludeSlowlogMetrics:    tst.excludeSlowlog,
				ExcludeCommandlogMetrics: tst.excludeCommandlog,
			})

			callsBefore := commandCalls(t, addr)
			names := collectMetricNames(e)
			callsAfter := commandCalls(t, addr)

			assertCommandsSent(t, slowlogCommands, callsBefore, callsAfter, !tst.excludeSlowlog)
			assertMetricsExported(t, slowlogMetrics, names, !tst.excludeSlowlog)
			assertCommandsSent(t, commandlogCommands, callsBefore, callsAfter, !tst.excludeCommandlog)
			assertMetricsExported(t, commandlogMetrics, names, !tst.excludeCommandlog)
		})
	}
}

func assertCommandsSent(t *testing.T, cmds []string, before, after map[string]int64, want bool) {
	t.Helper()
	for _, cmd := range cmds {
		if sent := after[cmd] > before[cmd]; sent != want {
			t.Errorf("command %q sent: %t, want %t", cmd, sent, want)
		}
	}
}

func assertMetricsExported(t *testing.T, metrics []string, names map[string]bool, want bool) {
	t.Helper()
	for _, metric := range metrics {
		if names[metric] != want {
			t.Errorf("metric %q exported: %t, want %t", metric, names[metric], want)
		}
	}
}

func collectMetricNames(e *Exporter) map[string]bool {
	chM := make(chan prometheus.Metric)
	go func() {
		e.Collect(chM)
		close(chM)
	}()

	names := map[string]bool{}
	for m := range chM {
		if sub := fqNameRE.FindStringSubmatch(m.Desc().String()); sub != nil {
			names[sub[1]] = true
		}
	}
	return names
}

// commandCalls returns the per-command call counts from INFO commandstats, keyed like "slowlog|len".
func commandCalls(t *testing.T, addr string) map[string]int64 {
	t.Helper()

	c, err := redis.DialURL(addr)
	if err != nil {
		t.Fatalf("couldn't connect to %s, err: %s", addr, err)
	}
	defer c.Close()

	info, err := redis.String(c.Do("INFO", "commandstats"))
	if err != nil {
		t.Fatalf("couldn't read INFO commandstats, err: %s", err)
	}

	calls := map[string]int64{}
	for _, line := range strings.Split(info, "\r\n") {
		rest, ok := strings.CutPrefix(line, "cmdstat_")
		if !ok {
			continue
		}
		cmd, stats, ok := strings.Cut(rest, ":")
		if !ok {
			continue
		}
		for _, kv := range strings.Split(stats, ",") {
			if n, ok := strings.CutPrefix(kv, "calls="); ok {
				calls[cmd], _ = strconv.ParseInt(n, 10, 64)
			}
		}
	}
	return calls
}

func setupSlowLog(t *testing.T, addr string) error {
	c, err := redis.DialURL(addr)
	if err != nil {
		t.Errorf("couldn't setup redis, err: %s ", err)
		return err
	}
	defer c.Close()

	_, err = c.Do("CONFIG", "SET", "SLOWLOG-LOG-SLOWER-THAN", 10000)
	if err != nil {
		t.Errorf("couldn't setup redis, err: %s ", err)
		return err
	}

	// Have to pass in the sleep time in seconds so we have to divide
	// the number of milliseconds by 1000 to get number of seconds
	_, err = c.Do("DEBUG", "SLEEP", latencyTestTimeToSleepInMillis/1000.0)
	if err != nil {
		t.Errorf("couldn't setup redis, err: %s ", err)
		return err
	}

	time.Sleep(time.Millisecond * 50)

	return nil
}

func resetSlowLog(t *testing.T, addr string) error {
	c, err := redis.DialURL(addr)
	if err != nil {
		t.Errorf("couldn't setup redis, err: %s ", err)
		return err
	}
	defer c.Close()

	_, err = c.Do("SLOWLOG", "RESET")
	if err != nil {
		t.Errorf("couldn't setup redis, err: %s ", err)
		return err
	}

	time.Sleep(time.Millisecond * 50)

	return nil
}

func slowLogEntries(cmd string, ids ...int64) []slowLogEntry {
	// newest first, like SLOWLOG GET
	entries := make([]slowLogEntry, 0, len(ids))
	for _, id := range ids {
		entries = append(entries, slowLogEntry{id: id, durationSeconds: 0.5, cmd: cmd})
	}
	return entries
}

func TestSlowLogTrackerBaselineAndNewEntries(t *testing.T) {
	tr := &slowLogTracker{}

	tr.ingest(slowLogEntries("get", 4, 3, 2), 50)
	if len(tr.snapshot()) != 0 || tr.missed != 0 {
		t.Fatalf("first call must only be a baseline, got stats: %+v missed: %v", tr.snapshot(), tr.missed)
	}

	tr.ingest(slowLogEntries("keys", 6, 5), 50)
	tr.ingest(slowLogEntries("keys", 6, 5), 50) // nothing new, must not count twice

	stats := tr.snapshot()
	if len(stats) != 1 || stats[0].cmd != "keys" || stats[0].calls != 2 || stats[0].durationSeconds != 1.0 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	if tr.missed != 0 {
		t.Errorf("missed: %v, want 0", tr.missed)
	}
}

func TestSlowLogTrackerMissedEntries(t *testing.T) {
	tr := &slowLogTracker{}
	tr.ingest(slowLogEntries("get", 10), 50)

	// IDs 11..20 happened but only the 3 newest are still in the slowlog
	tr.ingest(slowLogEntries("get", 20, 19, 18), 50)

	if tr.missed != 7 {
		t.Errorf("missed: %v, want 7", tr.missed)
	}
	if s := tr.snapshot(); len(s) != 1 || s[0].calls != 3 {
		t.Errorf("unexpected stats: %+v", s)
	}
}

func TestSlowLogTrackerEmptyBaselineAndReset(t *testing.T) {
	tr := &slowLogTracker{}
	tr.ingest(nil, 50) // empty slowlog on the first scrape

	tr.ingest(slowLogEntries("set", 1, 0), 50)
	if s := tr.snapshot(); len(s) != 1 || s[0].calls != 2 || tr.missed != 0 {
		t.Errorf("unexpected stats: %+v missed: %v", s, tr.missed)
	}

	// SLOWLOG RESET: log is empty, IDs keep increasing
	tr.ingest(nil, 50)
	tr.ingest(slowLogEntries("set", 2), 50)
	if s := tr.snapshot(); s[0].calls != 3 || tr.missed != 0 {
		t.Errorf("unexpected stats after reset: %+v missed: %v", s, tr.missed)
	}
}

func TestSlowLogTrackerServerRestart(t *testing.T) {
	tr := &slowLogTracker{}
	tr.ingest(slowLogEntries("get", 100), 50)
	tr.ingest(slowLogEntries("get", 101), 50)

	// restart: IDs start from 0 again, all visible entries are new
	tr.ingest(slowLogEntries("del", 1, 0), 50)

	stats := tr.snapshot()
	if len(stats) != 2 || stats[0].cmd != "del" || stats[0].calls != 2 || stats[1].cmd != "get" || stats[1].calls != 1 {
		t.Errorf("unexpected stats: %+v", stats)
	}
	if tr.missed != 0 {
		t.Errorf("missed: %v, want 0", tr.missed)
	}

	// tracking continues
	tr.ingest(slowLogEntries("del", 2, 1, 0), 50)
	if s := tr.snapshot(); s[0].calls != 3 {
		t.Errorf("unexpected stats: %+v", s)
	}
}

func TestSlowLogTrackerMaxDistinct(t *testing.T) {
	tr := &slowLogTracker{}
	tr.ingest(nil, 2)

	tr.ingest([]slowLogEntry{
		{id: 4, durationSeconds: 1, cmd: "d"},
		{id: 3, durationSeconds: 1, cmd: "c"},
		{id: 2, durationSeconds: 1, cmd: "b"},
		{id: 1, durationSeconds: 1, cmd: "a"},
		{id: 0, durationSeconds: 1, cmd: "a"},
	}, 2)
	tr.ingest(slowLogEntries("a", 5), 2) // known names keep their own series
	tr.ingest(slowLogEntries("z", 6), 2)

	got := map[string]float64{}
	for _, s := range tr.snapshot() {
		got[s.cmd] = s.calls
	}
	want := map[string]float64{"a": 3, "b": 1, "overflow": 3}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("got %v, want %v", got, want)
		}
	}
}

func TestParseSlowLogEntries(t *testing.T) {
	reply := []any{
		[]any{int64(7), int64(1700000000), int64(250000), []any{[]byte("GET"), []byte("secret-key")}, []byte("10.0.0.1:5000"), []byte("client")},
		[]any{int64(6), int64(1700000000), int64(1500000), []any{[]byte(" Keys "), []byte("*")}},
		[]any{int64(5), int64(1700000000), int64(1), []any{}}, // no command
		[]any{int64(4), int64(1700000000)}, // too short
		"garbage",                          // not an entry
		[]any{"x", int64(1700000000), int64(1), []any{[]byte("A")}}, // bad id
	}

	got := parseSlowLogEntries(reply)
	want := []slowLogEntry{
		{id: 7, durationSeconds: 0.25, cmd: "get"},
		{id: 6, durationSeconds: 1.5, cmd: "keys"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestSlowLogTrackerKeyStripsCredentials(t *testing.T) {
	if got := slowLogTrackerKey("redis://user:pass@host:6379"); got != "redis://host:6379" {
		t.Errorf("got %q", got)
	}
}

func TestSlowLogCommandMetrics(t *testing.T) {
	addr := os.Getenv("TEST_REDIS_URI")
	if addr == "" {
		t.Skip("missing env var TEST_REDIS_URI")
	}
	defer resetSlowLog(t, addr)
	resetSlowLog(t, addr)

	e := getTestExporterWithOptions(t, Options{Namespace: "test", InclSlowlogCommandMetrics: true})

	collect := func() map[string]float64 {
		chM := make(chan prometheus.Metric)
		go func() {
			e.Collect(chM)
			close(chM)
		}()
		res := map[string]float64{}
		for m := range chM {
			sub := fqNameRE.FindStringSubmatch(m.Desc().String())
			if sub == nil || !strings.HasPrefix(sub[1], "slowlog_") {
				continue
			}
			got := &dto.Metric{}
			_ = m.Write(got)
			key := sub[1]
			for _, l := range got.GetLabel() {
				if l.GetName() == "cmd" {
					key += "/" + l.GetValue()
				}
			}
			if c := got.GetCounter(); c != nil {
				res[key] = c.GetValue()
			}
		}
		return res
	}

	collect() // baseline
	setupSlowLog(t, addr)
	res := collect()

	if res["slowlog_command_calls_total/debug"] < 1 {
		t.Errorf("expected a slowlog entry for debug, got %v", res)
	}
	if res["slowlog_command_duration_seconds_total/debug"] <= 0 {
		t.Errorf("expected a duration for debug, got %v", res)
	}
	if _, ok := res["slowlog_missed_entries_total"]; !ok {
		t.Errorf("slowlog_missed_entries_total not exported, got %v", res)
	}

	before := res["slowlog_command_calls_total/debug"]
	if after := collect()["slowlog_command_calls_total/debug"]; after != before {
		t.Errorf("entries counted twice: %v -> %v", before, after)
	}

	e2 := getTestExporterWithOptions(t, Options{Namespace: "test"})
	chM := make(chan prometheus.Metric)
	go func() {
		e2.Collect(chM)
		close(chM)
	}()
	for m := range chM {
		if strings.Contains(m.Desc().String(), "slowlog_command") || strings.Contains(m.Desc().String(), "slowlog_missed") {
			t.Errorf("command metrics exported without the flag: %s", m.Desc())
		}
	}
}
