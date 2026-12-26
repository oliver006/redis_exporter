package exporter

import (
	"math"
	"strconv"
	"strings"

	"github.com/gomodule/redigo/redis"
	"github.com/prometheus/client_golang/prometheus"
	log "github.com/sirupsen/logrus"
)

// INFO MODULES has no types. Infer them only for fields without an explicit mapping.
func inferredModuleMetric(field string) (string, prometheus.ValueType) {
	name := sanitizeMetricName(field)
	for _, suffix := range []string{"_total", "_count", "_cnt"} {
		if stem, ok := strings.CutSuffix(name, suffix); ok {
			return "module_" + stem + "_total", prometheus.CounterValue
		}
	}
	return "module_" + name, prometheus.GaugeValue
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

	seen := make(map[string]bool)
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
			if err == nil && validModuleMetricValue(v, kind) && !seen[name] {
				seen[name] = true
				e.registerConstMetric(ch, name, v, kind)
			}
			continue
		}

		v, err := strconv.ParseFloat(value, 64)
		if err != nil {
			continue
		}

		name, kind := inferredModuleMetric(field)
		if !validModuleMetricValue(v, kind) || seen[name] {
			continue
		}
		// Built-in module_info and module_fork_* metrics already use this prefix.
		if e.metricDescriptions[name] != nil || e.includeMetric(name) {
			continue
		}

		// New fields are not cached: different module sets can appear on later scrapes.
		desc := newMetricDescr(e.options.Namespace, name, name+" metric", labels)
		metric, err := prometheus.NewConstMetric(desc, kind, v, values...)
		if err != nil {
			log.Debugf("extractModulesMetrics: %s", err)
			continue
		}
		seen[name] = true
		ch <- metric
	}
}
