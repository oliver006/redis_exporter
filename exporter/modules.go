package exporter

import (
	"math"
	"strconv"
	"strings"

	"github.com/gomodule/redigo/redis"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	log "github.com/sirupsen/logrus"
)

// Prometheus also checks the names generated when exposing histograms and summaries.
func reserveMetricFamily(names map[string]bool, name string, kind dto.MetricType) {
	names[name] = true
	switch kind {
	case dto.MetricType_HISTOGRAM:
		names[name+"_bucket"] = true
		fallthrough
	case dto.MetricType_SUMMARY:
		names[name+"_count"] = true
		names[name+"_sum"] = true
	}
}

func registeredMetricNames(reg *prometheus.Registry) map[string]bool {
	families, err := reg.Gather()
	if err != nil {
		log.Warnf("Could not gather all existing metric names: %s", err)
	}
	names := make(map[string]bool, len(families))
	for _, family := range families {
		reserveMetricFamily(names, family.GetName(), family.GetType())
	}
	return names
}

func validModuleMetricValue(v float64, kind prometheus.ValueType) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && (kind != prometheus.CounterValue || v >= 0)
}

func (e *Exporter) extractModulesMetrics(ch chan<- prometheus.Metric, c redis.Conn) {
	info, err := redis.String(doRedisCmd(c, "INFO", "MODULES"))
	if err != nil {
		log.Errorf("extractModulesMetrics() err: %s", err)
		return
	}

	// Reserve existing names even when their source fields are absent this scrape.
	reserved := map[string]bool{
		"exporter_build_info":                   true,
		"exporter_last_scrape_duration_seconds": true,
		"exporter_scrapes_total":                true,
		"target_scrape_request_errors_total":    true,
	}
	reserveMetricFamily(reserved, "commands_latencies_usec", dto.MetricType_HISTOGRAM)
	reserveMetricFamily(reserved, "latency_percentiles_usec", dto.MetricType_SUMMARY)
	reserveMetricFamily(reserved, "exporter_scrape_duration_seconds", dto.MetricType_SUMMARY)
	for _, name := range e.metricMapGauges {
		reserved[name] = true
	}
	for _, name := range e.metricMapCounters {
		reserved[name] = true
	}
	isReserved := func(name string) bool {
		return reserved[name] || e.metricDescriptions[name] != nil ||
			e.collectorMetricNames[prometheus.BuildFQName(e.options.Namespace, "", name)]
	}
	var labels, values []string
	if e.options.AppendInstanceRoleLabel {
		labels, values = []string{"instance_role"}, []string{e.instanceRole}
	}

	for line := range strings.SplitSeq(info, "\n") {
		log.Debugf("info: %s", line)

		field, value, ok := strings.Cut(strings.TrimSuffix(line, "\r"), ":")
		if !ok || field == "" || strings.HasPrefix(field, "#") {
			continue
		}

		if field == "module" {
			// module format: 'module:name=<module-name>,ver=21005,api=1,filters=0,usedby=[],using=[],options=[]'
			module := strings.Split(value, ",")
			if len(module) != 7 {
				continue
			}
			extractModuleVal := func(s string) string {
				parts := strings.SplitN(s, "=", 2)
				if len(parts) != 2 {
					return ""
				}
				return parts[1]
			}
			e.registerConstMetricGauge(ch, "module_info", 1,
				extractModuleVal(module[0]),
				extractModuleVal(module[1]),
				extractModuleVal(module[2]),
				extractModuleVal(module[3]),
				extractModuleVal(module[4]),
				extractModuleVal(module[5]),
			)
			continue
		}

		// Existing mappings win and retain their names, types, and parsing.
		if e.metricMapGauges[field] != "" || e.metricMapCounters[field] != "" {
			name, v, kind, err := e.parseConstMetric(field, value)
			if err == nil && validModuleMetricValue(v, kind) {
				e.registerConstMetric(ch, name, v, kind)
			}
			continue
		}

		v, err := strconv.ParseFloat(value, 64)
		if err != nil {
			continue
		}

		name := sanitizeMetricName(field)
		if isReserved(name) {
			continue
		}
		kind := prometheus.GaugeValue
		// INFO does not provide metric types. Apply the convention only to unmapped fields.
		for _, suffix := range []string{"_total", "_count", "_cnt"} {
			if stem, ok := strings.CutSuffix(name, suffix); ok {
				name = stem + "_total"
				kind = prometheus.CounterValue
				break
			}
		}
		if !validModuleMetricValue(v, kind) || isReserved(name) {
			continue
		}

		// New fields are not cached: different module sets can appear on later scrapes.
		desc := newMetricDescr(e.options.Namespace, name, name+" metric", labels)
		metric, err := prometheus.NewConstMetric(desc, kind, v, values...)
		if err != nil {
			log.Debugf("extractModulesMetrics: %s", err)
			continue
		}
		reserved[name] = true
		ch <- metric
	}
}
