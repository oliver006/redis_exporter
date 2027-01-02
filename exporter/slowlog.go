package exporter

import (
	"github.com/oliver006/redigo/redis"
	"github.com/prometheus/client_golang/prometheus"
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
		entry, err := redis.Values(values[0], nil)
		if err != nil {
			// A parse error doesn't mean the slow log is empty.
			return
		}
		if len(entry) > 0 {
			if id, ok := entry[0].(int64); ok {
				slowlogLastID = id
			}
		}
		if len(entry) > 2 {
			if dur, ok := entry[2].(int64); ok {
				lastSlowExecutionDurationSeconds = float64(dur) / 1e6
			}
		}
	}

	e.registerConstMetricGauge(ch, "slowlog_last_id", float64(slowlogLastID))
	e.registerConstMetricGauge(ch, "last_slow_execution_duration_seconds", lastSlowExecutionDurationSeconds)
}
