package exporter

import (
	"net/url"
	"sort"
	"strings"
	"sync"

	"github.com/gomodule/redigo/redis"
	"github.com/prometheus/client_golang/prometheus"
	log "github.com/sirupsen/logrus"
)

const (
	defaultSlowLogCommandsCount       = 128
	defaultSlowLogCommandsMaxDistinct = 50
	slowLogOverflowCmd                = "overflow"
)

func (e *Exporter) extractSlowLogMetrics(ch chan<- prometheus.Metric, c redis.Conn) {
	if reply, err := redis.Int64(doRedisCmd(c, "SLOWLOG", "LEN")); err == nil {
		e.registerConstMetricGauge(ch, "slowlog_length", float64(reply))
	}

	values, err := redis.Values(doRedisCmd(c, "SLOWLOG", "GET", "1"))
	if err != nil {
		return
	}

	var slowlogLastID int64
	var lastSlowExecutionDurationSeconds float64

	if len(values) > 0 {
		if values, err = redis.Values(values[0], err); err == nil && len(values) > 0 {
			if id, ok := values[0].(int64); ok {
				slowlogLastID = id
			}
			if len(values) > 2 {
				if dur, ok := values[2].(int64); ok {
					lastSlowExecutionDurationSeconds = float64(dur) / 1e6
				}
			}
		}
	}

	e.registerConstMetricGauge(ch, "slowlog_last_id", float64(slowlogLastID))
	e.registerConstMetricGauge(ch, "last_slow_execution_duration_seconds", lastSlowExecutionDurationSeconds)
}

// extractSlowLogCommandMetrics aggregates the recent SLOWLOG entries by command name.
// Only the command name (first word) of an entry is read, never its arguments, client address or client name.
func (e *Exporter) extractSlowLogCommandMetrics(ch chan<- prometheus.Metric, c redis.Conn) {
	count := e.options.SlowlogCommandsCount
	if count <= 0 {
		count = defaultSlowLogCommandsCount
	}
	maxDistinct := int(e.options.SlowlogCommandsMaxDistinct)
	if maxDistinct <= 0 {
		maxDistinct = defaultSlowLogCommandsMaxDistinct
	}

	values, err := redis.Values(doRedisCmd(c, "SLOWLOG", "GET", count))
	if err != nil {
		log.Debugf("SLOWLOG GET %d err: %s", count, err)
		return
	}

	stats, missed := slowLogTrackers.ingest(slowLogTrackerKey(e.redisAddr), parseSlowLogEntries(values), maxDistinct)

	e.registerConstMetric(ch, "slowlog_missed_entries_total", missed, prometheus.CounterValue)
	for _, s := range stats {
		e.registerConstMetric(ch, "slowlog_command_calls_total", s.calls, prometheus.CounterValue, s.cmd)
		e.registerConstMetric(ch, "slowlog_command_duration_seconds_total", s.durationSeconds, prometheus.CounterValue, s.cmd)
	}
}

type slowLogEntry struct {
	id              int64
	durationSeconds float64
	cmd             string
}

type slowLogCmdStats struct {
	cmd             string
	calls           float64
	durationSeconds float64
}

// parseSlowLogEntries converts a SLOWLOG GET reply to entries, entries that can't be parsed are skipped.
func parseSlowLogEntries(values []any) []slowLogEntry {
	entries := make([]slowLogEntry, 0, len(values))
	for _, v := range values {
		fields, err := redis.Values(v, nil)
		if err != nil || len(fields) < 4 {
			continue
		}
		id, err := redis.Int64(fields[0], nil)
		if err != nil {
			continue
		}
		micros, err := redis.Int64(fields[2], nil)
		if err != nil {
			continue
		}
		args, err := redis.Values(fields[3], nil)
		if err != nil || len(args) == 0 {
			continue
		}
		name, err := redis.String(args[0], nil)
		if err != nil {
			continue
		}
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			continue
		}
		entries = append(entries, slowLogEntry{id: id, durationSeconds: float64(micros) / 1e6, cmd: name})
	}
	return entries
}

// slowLogTracker aggregates slowlog entries of one target by command name.
type slowLogTracker struct {
	initialized bool
	lastID      int64 // newest slowlog ID seen so far, -1 if the slowlog was empty
	missed      float64
	stats       map[string]*slowLogCmdStats
}

// ingest adds the entries that are newer than the ones seen in earlier calls.
//   - the first call is a baseline, existing entries aren't counted
//   - slowlog IDs are consecutive, so a gap between the last seen ID and the newest ID
//     that isn't covered by the new entries is counted as missed
//   - a newest ID lower than the last seen one means the server restarted, all visible entries are counted
//   - SLOWLOG RESET empties the log but IDs keep increasing, so nothing special is needed
func (t *slowLogTracker) ingest(entries []slowLogEntry, maxDistinct int) {
	newest := int64(-1)
	for _, en := range entries {
		newest = max(newest, en.id)
	}

	if !t.initialized {
		t.initialized = true
		t.lastID = newest
		return
	}

	if len(entries) == 0 || newest == t.lastID {
		return
	}

	fresh := entries
	if newest > t.lastID {
		fresh = make([]slowLogEntry, 0, len(entries))
		for _, en := range entries {
			if en.id > t.lastID {
				fresh = append(fresh, en)
			}
		}
		if t.lastID >= 0 {
			if gap := newest - t.lastID - int64(len(fresh)); gap > 0 {
				t.missed += float64(gap)
			}
		}
	}
	t.lastID = newest
	// oldest first, so the cardinality cap is deterministic and favors names seen earlier
	sort.Slice(fresh, func(i, j int) bool { return fresh[i].id < fresh[j].id })

	for _, en := range fresh {
		t.add(en, maxDistinct)
	}
}

func (t *slowLogTracker) add(en slowLogEntry, maxDistinct int) {
	if t.stats == nil {
		t.stats = map[string]*slowLogCmdStats{}
	}

	key := en.cmd
	if _, ok := t.stats[key]; !ok {
		distinct := len(t.stats)
		if _, hasOverflow := t.stats[slowLogOverflowCmd]; hasOverflow {
			distinct--
		}
		if distinct >= maxDistinct {
			key = slowLogOverflowCmd
		}
	}

	s := t.stats[key]
	if s == nil {
		s = &slowLogCmdStats{cmd: key}
		t.stats[key] = s
	}
	s.calls++
	s.durationSeconds += en.durationSeconds
}

// snapshot returns a copy of the stats sorted by command name.
func (t *slowLogTracker) snapshot() []slowLogCmdStats {
	out := make([]slowLogCmdStats, 0, len(t.stats))
	for _, s := range t.stats {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].cmd < out[j].cmd })
	return out
}

// slowLogTrackerSet keeps one tracker per target. The state has to outlive an Exporter
// because the /scrape endpoint creates a new Exporter for every request.
type slowLogTrackerSet struct {
	sync.Mutex
	byTarget map[string]*slowLogTracker
}

var slowLogTrackers = &slowLogTrackerSet{byTarget: map[string]*slowLogTracker{}}

func (s *slowLogTrackerSet) ingest(target string, entries []slowLogEntry, maxDistinct int) ([]slowLogCmdStats, float64) {
	s.Lock()
	defer s.Unlock()

	t := s.byTarget[target]
	if t == nil {
		t = &slowLogTracker{}
		s.byTarget[target] = t
	}
	t.ingest(entries, maxDistinct)
	return t.snapshot(), t.missed
}

// slowLogTrackerKey identifies a target by its address without credentials.
func slowLogTrackerKey(addr string) string {
	u, err := url.Parse(addr)
	if err != nil {
		return addr
	}
	u.User = nil
	return u.String()
}
