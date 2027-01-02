package exporter

import (
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/gomodule/redigo/redis"
	"github.com/oliver006/redis_exporter/internal/log"
	"github.com/prometheus/client_golang/prometheus"
)

var (
	logLatestErrOnce, logHistogramErrOnce sync.Once

	extractUsecRegexp = regexp.MustCompile(`(?m)^cmdstat_([^:\s]+):.*usec=([0-9]+).*$`)
)

func (e *Exporter) extractLatencyMetrics(ch chan<- prometheus.Metric, infoAll string, c redis.Conn) {
	e.extractLatencyLatestMetrics(ch, c)
	e.extractLatencyHistogramMetrics(ch, infoAll, c)
}

func (e *Exporter) extractLatencyLatestMetrics(outChan chan<- prometheus.Metric, redisConn redis.Conn) {
	reply, err := redis.Values(doRedisCmd(redisConn, "LATENCY", "LATEST"))
	if err != nil {
		/*
			this can be a little too verbose, see e.g. https://github.com/oliver006/redis_exporter/issues/495
			unknown commands are expected on targets such as Sentinel; other errors
			are logged only once as an Error and always as Debugf()
		*/
		if !strings.HasPrefix(err.Error(), "ERR unknown command") {
			logLatestErrOnce.Do(func() {
				log.Errorf("WARNING, LOGGED ONCE ONLY: cmd LATENCY LATEST, err: %s", err)
			})
		}
		log.Debugf("cmd LATENCY LATEST, err: %s", err)
		return
	}

	for _, l := range reply {
		if latencyResult, err := redis.Values(l, nil); err == nil {
			var eventName string
			var spikeLast, spikeDuration, maxLatency int64
			if _, err := redis.Scan(latencyResult, &eventName, &spikeLast, &spikeDuration, &maxLatency); err == nil {
				spikeDurationSeconds := float64(spikeDuration) / 1e3
				e.registerConstMetricGauge(outChan, "latency_spike_last", float64(spikeLast), eventName)
				e.registerConstMetricGauge(outChan, "latency_spike_duration_seconds", spikeDurationSeconds, eventName)
			}
		}
	}
}

/*
https://redis.io/docs/latest/commands/latency-histogram/
*/
func (e *Exporter) extractLatencyHistogramMetrics(outChan chan<- prometheus.Metric, infoAll string, redisConn redis.Conn) {
	reply, err := redis.Values(doRedisCmd(redisConn, "LATENCY", "HISTOGRAM"))
	if err != nil {
		if !strings.HasPrefix(err.Error(), "ERR unknown command") {
			logHistogramErrOnce.Do(func() {
				log.Errorf("WARNING, LOGGED ONCE ONLY: cmd LATENCY HISTOGRAM, err: %s", err)
			})
		}
		log.Debugf("cmd LATENCY HISTOGRAM, err: %s", err)
		return
	}

	totalUsecs := extractTotalUsecs(infoAll)

	for i := 0; i+1 < len(reply); i += 2 {
		cmd, _ := redis.String(reply[i], nil)
		details, _ := redis.Values(reply[i+1], nil)

		var totalCalls uint64
		var bucketInfo []uint64

		if _, err := redis.Scan(details, nil, &totalCalls, nil, &bucketInfo); err != nil {
			break
		}

		buckets := map[float64]uint64{}

		for j := 0; j+1 < len(bucketInfo); j += 2 {
			usec := float64(bucketInfo[j])
			count := bucketInfo[j+1]
			buckets[usec] = count
		}

		e.createMetricDescription("commands_latencies_usec", []string{"cmd"})
		e.registerConstHistogram(outChan, "commands_latencies_usec", totalCalls, float64(totalUsecs[cmd]), buckets, cmd)
	}
}

// extractTotalUsecs returns the total usecs per command from the commandstats in infoAll.
// The usecs of a subcommand such as "config|get" are also added to its container command "config".
func extractTotalUsecs(infoAll string) map[string]uint64 {
	totals := map[string]uint64{}

	matches := extractUsecRegexp.FindAllStringSubmatch(infoAll, -1)
	for _, match := range matches {
		usecs, err := strconv.ParseUint(match[2], 10, 0)
		if err != nil {
			log.Warnf("Unable to parse uint from string \"%s\": %v", match[2], err)
			continue
		}

		cmd := match[1]
		totals[cmd] += usecs
		if container, _, ok := strings.Cut(cmd, "|"); ok {
			totals[container] += usecs
		}
	}

	return totals
}
