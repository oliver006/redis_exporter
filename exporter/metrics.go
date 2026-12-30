package exporter

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
	log "github.com/sirupsen/logrus"
)

var metricNameRE = regexp.MustCompile(`[^a-zA-Z0-9_]`)
var activeTimeIOThreadRE = regexp.MustCompile(`^used_active_time_io_thread_([0-9]+)$`)
var ioThreadRE = regexp.MustCompile(`^io_thread_([0-9]+)$`)

func sanitizeMetricName(n string) string {
	return metricNameRE.ReplaceAllString(n, "_")
}

func newMetricDescr(namespace string, metricName string, docString string, labels []string) *prometheus.Desc {
	return prometheus.NewDesc(prometheus.BuildFQName(namespace, "", metricName), docString, labels, nil)
}

func (e *Exporter) includeMetric(s string) bool {
	if strings.HasPrefix(s, "db") || strings.HasPrefix(s, "cmdstat_") || strings.HasPrefix(s, "cluster_") {
		return true
	}
	if activeTimeIOThreadRE.MatchString(s) {
		return true
	}
	if _, ok := e.metricMapGauges[s]; ok {
		return true
	}

	_, ok := e.metricMapCounters[s]
	return ok
}

func (e *Exporter) parseAndRegisterConstMetric(ch chan<- prometheus.Metric, fieldKey, fieldValue string) {
	if matches := activeTimeIOThreadRE.FindStringSubmatch(fieldKey); matches != nil {
		val, err := strconv.ParseFloat(fieldValue, 64)
		if err != nil {
			log.Debugf("couldn't parse %s, err: %s", fieldValue, err)
			return
		}
		e.createMetricDescription("active_time_io_thread_seconds_total", []string{"thread"})
		e.registerConstMetric(ch, "active_time_io_thread_seconds_total", val, prometheus.CounterValue, matches[1])
		return
	}

	name, val, kind, err := e.parseConstMetric(fieldKey, fieldValue)
	if err != nil {
		log.Debugf("couldn't parse %s, err: %s", fieldValue, err)
		return
	}
	e.registerConstMetric(ch, name, val, kind)
}

func (e *Exporter) parseConstMetric(fieldKey, fieldValue string) (string, float64, prometheus.ValueType, error) {
	orgMetricName := sanitizeMetricName(fieldKey)
	metricName := orgMetricName
	if newName, ok := e.metricMapGauges[metricName]; ok {
		metricName = newName
	} else {
		if newName, ok := e.metricMapCounters[metricName]; ok {
			metricName = newName
		}
	}

	var err error
	var val float64

	switch fieldValue {

	case "ok", "true":
		val = 1

	case "err", "fail", "false":
		val = 0

	default:
		val, err = strconv.ParseFloat(fieldValue, 64)
	}
	if err != nil {
		return "", 0, 0, err
	}

	t := prometheus.GaugeValue
	if e.metricMapCounters[orgMetricName] != "" {
		t = prometheus.CounterValue
	}

	switch metricName {
	case "latest_fork_usec":
		metricName = "latest_fork_seconds"
		val = val / 1e6
	case "slowlog_commands_duration_seconds_max", "slowlog_commands_duration_seconds_total":
		val /= 1e3
	}

	return metricName, val, t, nil
}

func (e *Exporter) registerConstMetricGauge(ch chan<- prometheus.Metric, metric string, val float64, labels ...string) {
	e.registerConstMetric(ch, metric, val, prometheus.GaugeValue, labels...)
}

func (e *Exporter) registerConstMetric(ch chan<- prometheus.Metric, metric string, val float64, valType prometheus.ValueType, labelValues ...string) {
	var desc *prometheus.Desc
	if len(labelValues) == 0 {
		desc = e.createMetricDescription(metric, nil)
	} else {
		desc = e.mustFindMetricDescription(metric)
	}

	if e.options.AppendInstanceRoleLabel && metric != "exporter_last_scrape_connect_time_seconds" && metric != "exporter_last_scrape_ping_time_seconds" {
		labelValues = append(labelValues, e.instanceRole) // append instance_role label to all metrics
	}
	m, err := prometheus.NewConstMetric(desc, valType, val, labelValues...)
	if err != nil {
		log.Debugf("registerConstMetric( %s , %.2f) err: %s", metric, val, err)
		return
	}

	ch <- m
}

func (e *Exporter) registerConstSummary(ch chan<- prometheus.Metric, metric string, count uint64, sum float64, latencyMap map[float64]float64, labelValues ...string) {
	if e.options.AppendInstanceRoleLabel { // append instance_role label to all metrics
		labelValues = append(labelValues, e.instanceRole)
	}
	// Create a constant summary from values we got from a 3rd party telemetry system.
	summary := prometheus.MustNewConstSummary(
		e.mustFindMetricDescription(metric),
		count, sum,
		latencyMap,
		labelValues...,
	)
	ch <- summary
}

func (e *Exporter) registerConstHistogram(ch chan<- prometheus.Metric, metric string, count uint64, sum float64, buckets map[float64]uint64, labelValues ...string) {
	if e.options.AppendInstanceRoleLabel { // append instance_role label to all metrics
		labelValues = append(labelValues, e.instanceRole)
	}
	histogram := prometheus.MustNewConstHistogram(
		e.mustFindMetricDescription(metric),
		count, sum,
		buckets,
		labelValues...,
	)
	ch <- histogram
}

func (e *Exporter) mustFindMetricDescription(metricName string) *prometheus.Desc {
	description, found := e.metricDescriptions[metricName]
	if !found {
		panic(fmt.Sprintf("couldn't find metric description for %s", metricName))
	}
	return description
}

func (e *Exporter) createMetricDescription(metricName string, labels []string) *prometheus.Desc {
	if e.options.AppendInstanceRoleLabel && metricName != "exporter_last_scrape_connect_time_seconds" && metricName != "exporter_last_scrape_ping_time_seconds" {
		labels = append(labels, "instance_role") // append instance_role label to all metrics (except 2 collected before instanceRole)
	}

	if desc, found := e.metricDescriptions[metricName]; found {
		// rebuild when a dynamic-label metric changes its labels at runtime
		if len(labels) == 0 || slices.Equal(e.metricDescriptionLabels[metricName], labels) {
			return desc
		}
	}

	if e.metricDescriptionLabels == nil {
		e.metricDescriptionLabels = map[string][]string{}
	}
	d := newMetricDescr(e.options.Namespace, metricName, metricName+" metric", labels)
	e.metricDescriptions[metricName] = d
	e.metricDescriptionLabels[metricName] = labels
	return d
}
