package exporter

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/oliver006/redigo/redis"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

const (
	latencyTestTimeToSleepInMillis = 200
)

func TestLatencySpike(t *testing.T) {
	addr := requireTestURI(t, "TEST_REDIS_URI")
	e := newTestExporter(t, addr, Options{Namespace: "test"})

	setupLatency(t, addr)
	defer resetLatency(t, addr)

	chM := make(chan prometheus.Metric)
	go func() {
		e.Collect(chM)
		close(chM)
	}()

	for m := range chM {
		if strings.Contains(m.Desc().String(), "latency_spike_duration_seconds") {
			got := &dto.Metric{}
			m.Write(got)

			// The metric value is in seconds, but our sleep interval is specified
			// in milliseconds, so we need to convert
			val := got.GetGauge().GetValue() * 1000
			// Because we're dealing with latency, there might be a slight delay
			// even after sleeping for a specific amount of time so checking
			// to see if we're between +-5 of our expected value
			if math.Abs(float64(latencyTestTimeToSleepInMillis)-val) > 5 {
				t.Errorf("values not matching, %f != %f", float64(latencyTestTimeToSleepInMillis), val)
			}
		}
	}

	resetLatency(t, addr)

	chM = make(chan prometheus.Metric)
	go func() {
		e.Collect(chM)
		close(chM)
	}()

	for m := range chM {
		switch m := m.(type) {
		case prometheus.Gauge:
			if strings.Contains(m.Desc().String(), "latency_spike_duration_seconds") {
				t.Errorf("latency threshold was not reset")
			}
		}
	}
}

func setupLatency(t *testing.T, addr string) error {
	c, err := redis.DialURL(addr)
	if err != nil {
		t.Errorf("couldn't setup redis, err: %s ", err)
		return err
	}
	defer c.Close()

	_, err = c.Do("CONFIG", "SET", "LATENCY-MONITOR-THRESHOLD", 100)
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

func resetLatency(t *testing.T, addr string) error {
	c, err := redis.DialURL(addr)
	if err != nil {
		t.Errorf("couldn't setup redis, err: %s ", err)
		return err
	}
	defer c.Close()

	_, err = c.Do("LATENCY", "RESET")
	if err != nil {
		t.Errorf("couldn't setup redis, err: %s ", err)
		return err
	}

	time.Sleep(time.Millisecond * 50)

	return nil
}

func TestLatencyHistogram(t *testing.T) {
	addr := requireTestURI(t, "TEST_REDIS_URI")

	// Since Redis 7.0.0 we should have latency histogram stats
	e := newTestExporter(t, addr, Options{Namespace: "test"})
	setupTestKeys(t, addr)

	want := map[string]bool{"commands_latencies_usec": false}
	commandStatsCheck(t, e, want)
	deleteTestKeys(t, addr)
}

func TestExtractTotalUsecs(t *testing.T) {
	statsOutString := `# Commandstats
cmdstat_testerr|1:calls=1,usec_per_call=5.00,rejected_calls=0,failed_calls=0
cmdstat_testerr:calls=1,usec=2,usec_per_call=5.00,rejected_calls=0,failed_calls=0
cmdstat_testerr2:calls=1,usec=-2,usec_per_call=5.00,rejected_calls=0,failed_calls=0
cmdstat_testerr3:calls=1,usec=` + fmt.Sprintf("%d1", uint64(math.MaxUint64)) + `,usec_per_call=5.00,rejected_calls=0,failed_calls=0
cmdstat_config|get:calls=69103,usec=15005068,usec_per_call=217.14,rejected_calls=0,failed_calls=0
cmdstat_config|set:calls=3,usec=58,usec_per_call=19.33,rejected_calls=0,failed_calls=3
cmdstat_georadius_ro:calls=4,usec=120,usec_per_call=30.00,rejected_calls=0,failed_calls=0
cmdstat_restore-asking:calls=2,usec=40,usec_per_call=20.00,rejected_calls=0,failed_calls=0
cmdstat_client|no-evict:calls=1,usec=7,usec_per_call=7.00,rejected_calls=0,failed_calls=0
cmdstat_json.get:calls=5,usec=250,usec_per_call=50.00,rejected_calls=0,failed_calls=0
cmdstat_FT.SEARCH:calls=2,usec=900,usec_per_call=450.00,rejected_calls=0,failed_calls=0

# Latencystats
latency_percentiles_usec_pubsub|channels:p50=5.023,p99=5.023,p99.9=5.023
latency_percentiles_usec_config|get:p50=272.383,p99=346.111,p99.9=395.263
latency_percentiles_usec_config|set:p50=23.039,p99=27.007,p99.9=27.007`

	testMap := map[string]uint64{
		"config|set": 58,
		"config":     58 + 15005068,
		"testerr|1":  0,
		"testerr":    2 + 0,
		"testerr2":   0,
		"testerr3":   0,

		"georadius_ro":    120,
		"restore-asking":  40,
		"client|no-evict": 7,
		"client":          7,
		"json.get":        250,
		"FT.SEARCH":       900,
	}

	totals := extractTotalUsecs(statsOutString)
	for cmd, expected := range testMap {
		if res := totals[cmd]; res != expected {
			t.Errorf("Incorrect usec extracted. Expected %d but got %d!", expected, res)
		}
	}
}

func TestLatencyStats(t *testing.T) {
	redisSevenAddr := requireTestURI(t, "TEST_REDIS_URI")

	// Since Redis v7 we should have extended latency stats (summary of command latencies)
	e := newTestExporter(t, redisSevenAddr, Options{Namespace: "test"})
	setupTestKeys(t, redisSevenAddr)

	want := map[string]bool{"latency_percentiles_usec": false}
	commandStatsCheck(t, e, want)
	deleteTestKeys(t, redisSevenAddr)
}
