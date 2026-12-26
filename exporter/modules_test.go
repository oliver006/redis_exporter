package exporter

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	dto "github.com/prometheus/client_model/go"
)

func testModuleMetrics(t *testing.T, addr string, wantedMetrics []string) {
	t.Helper()

	for _, inclModules := range []bool{true, false} {
		t.Run(fmt.Sprintf("inclModulesMetrics:%t", inclModules), func(t *testing.T) {
			e, _ := NewRedisExporter(addr, Options{Namespace: "test", InclModulesMetrics: inclModules})

			chM := make(chan prometheus.Metric)
			go func() {
				e.Collect(chM)
				close(chM)
			}()

			found := map[string]bool{}
			for m := range chM {
				desc := m.Desc().String()
				for _, want := range wantedMetrics {
					if strings.Contains(desc, want) {
						found[want] = true
					}
				}
			}

			for _, want := range wantedMetrics {
				if inclModules && !found[want] {
					t.Errorf("%s was *not* found in Redis Modules metrics but expected", want)
				}
				if !inclModules && found[want] {
					t.Errorf("%s was *found* in Redis Modules metrics but *not* expected", want)
				}
			}
		})
	}
}

func TestModulesv80(t *testing.T) {
	if os.Getenv("TEST_REDIS8_URI") == "" {
		t.Skipf("TEST_REDIS8_URI not set - skipping")
	}

	testModuleMetrics(t, os.Getenv("TEST_REDIS8_URI"), []string{
		"module_info",
		"search_number_of_indexes",
		"search_number_of_active_indexes",
		"search_number_of_active_indexes_running_queries",
		"search_number_of_active_indexes_indexing",
		"search_total_active_write_threads",
		"search_indexing_time_ms_total",
		"search_total_num_docs_in_indexes",
	})
}

func TestModulesValkey(t *testing.T) {
	if os.Getenv("TEST_VALKEY9_BUNDLE_URI") == "" {
		t.Skipf("TEST_VALKEY9_BUNDLE_URI not set - skipping")
	}

	testModuleMetrics(t, os.Getenv("TEST_VALKEY9_BUNDLE_URI"), []string{
		"module_info",
		"search_number_of_indexes",
		"bf_bloom_total_memory_bytes",
		"bf_bloom_num_objects",
		"bf_bloom_num_filters_across_objects",
		"bf_bloom_num_items_across_objects",
		"bf_bloom_capacity_across_objects",
		"json_total_memory_bytes",
		"json_num_documents",
		"search_used_memory_bytes",
		"search_number_of_attributes",
		"search_total_indexed_documents",
		"search_query_queue_size",
		"search_writer_queue_size",
		"search_string_interning_store_size",
		"search_vector_registry_entry_count",
		"search_vector_registry_pending_unshare_count",
		"bf_bloom_defrag_hits_total",
		"bf_bloom_defrag_misses_total",
		"search_worker_pool_suspend_count",
		"search_writer_resumed_count",
		"search_reader_resumed_count",
		"search_writer_suspension_expired_count",
		"search_rdb_load_success_count",
		"search_rdb_load_failure_count",
		"search_rdb_save_success_count",
		"search_rdb_save_failure_count",
		"search_successful_requests_count",
		"search_failure_requests_count",
		"search_hybrid_requests_count",
		"search_inline_filtering_requests_count",
		"search_hnsw_add_exceptions_count",
		"search_hnsw_remove_exceptions_count",
		"search_hnsw_modify_exceptions_count",
		"search_hnsw_search_exceptions_count",
		"search_hnsw_create_exceptions_count",
		"search_vector_registry_sharing_active",
		"search_vector_registry_dedup_count",
		"search_vector_registry_shared_externally_count",
		"search_vector_registry_shared_externally_errors",
	})
}

// Exercise INFO MODULES parsing without depending on the installed search module version.
func TestModuleVectorMetrics(t *testing.T) {
	for _, tt := range []struct {
		field   string
		metric  string
		counter bool
	}{
		{"search_vector_externing_hash_extern_errors", "search_vector_externing_hash_extern_errors", false},
		{"search_vector_externing_num_lru_entries", "search_vector_externing_num_lru_entries", false},
		{"search_vector_externing_entry_count", "search_vector_externing_entry_count", true},
		{"search_vector_externing_generated_value_cnt", "search_vector_externing_generated_value_count", true},
		{"search_vector_externing_lru_promote_cnt", "search_vector_externing_lru_promote_count", true},
		{"search_vector_externing_deferred_entry_cnt", "search_vector_externing_deferred_entry_count", true},
		{"search_vector_registry_entry_cnt", "search_vector_registry_entry_count", false},
		{"search_vector_registry_pending_unshare_cnt", "search_vector_registry_pending_unshare_count", false},
		{"search_vector_registry_sharing_active", "search_vector_registry_sharing_active", false},
		{"search_vector_registry_dedup_cnt", "search_vector_registry_dedup_count", true},
		{"search_vector_registry_shared_externally_cnt", "search_vector_registry_shared_externally_count", true},
		{"search_vector_registry_shared_externally_errors", "search_vector_registry_shared_externally_errors", true},
	} {
		t.Run(tt.field, func(t *testing.T) {
			e, err := NewRedisExporter("", Options{Namespace: "test"})
			if err != nil {
				t.Fatal(err)
			}
			for _, value := range []int{1, 0} {
				conn := &queuedRedisConn{replies: []redisReply{{value: []byte(fmt.Sprintf("# Modules\r\n%s:%d\r\n", tt.field, value))}}}
				ch := make(chan prometheus.Metric, 1)
				e.extractModulesMetrics(ch, conn)
				close(ch)
				count := 0
				for m := range ch {
					count++
					if !strings.Contains(m.Desc().String(), `"test_`+tt.metric+`"`) {
						t.Errorf("unexpected metric: %s", m.Desc())
					}
					var metric dto.Metric
					if err := m.Write(&metric); err != nil {
						t.Fatal(err)
					}
					if tt.counter {
						if metric.Counter == nil || metric.Counter.GetValue() != float64(value) {
							t.Errorf("want counter %d, got %s", value, &metric)
						}
					} else if metric.Gauge == nil || metric.Gauge.GetValue() != float64(value) {
						t.Errorf("want gauge %d, got %s", value, &metric)
					}
				}
				if count != 1 {
					t.Fatalf("got %d metrics, want 1", count)
				}
			}
		})
	}
}

func TestUnmappedModuleMetrics(t *testing.T) {
	e, err := NewRedisExporter("", Options{Namespace: "test", AppendInstanceRoleLabel: true})
	if err != nil {
		t.Fatal(err)
	}
	e.instanceRole = "master"
	info := "# Modules\r\n" +
		"search_vector_registry_entry_count:99\r\n" + // Reserved legacy alias, before its real source.
		"search_vector_registry_entry_cnt:4\r\n" +
		"search_successful_requests_count:-1\r\n" +
		"search_failure_requests_count:NaN\r\n" +
		"search_number_of_indexes:+Inf\r\n" +
		"search_vector_registry_sharing_active:true\r\n" +
		"search_global_idle:-2\r\n" +
		"search_vector_requests_count:0\r\n" +
		"custom-events_cnt:5\r\n" +
		"custom_events_total:9\r\n" + // Collides after sanitizing and normalizing.
		"custom_temperature:-1.25\r\n" +
		"custom_already_total:6\r\n" +
		"custom_negative_count:-1\r\n" +
		"custom_nan:NaN\r\n" +
		"custom_inf_total:+Inf\r\n" +
		"custom_server:host=localhost,status=healthy\r\n" +
		"custom_healthy:true\r\n" +
		"exporter_scrapes_total:1\r\n" +
		"up:1\r\n"

	// The same unknown fields must still be exposed on subsequent scrapes.
	for scrape := range 2 {
		want := map[string]struct {
			kind dto.MetricType
			val  float64
		}{
			"test_search_vector_registry_entry_count":    {dto.MetricType_GAUGE, 4},
			"test_search_vector_registry_sharing_active": {dto.MetricType_GAUGE, 1},
			"test_search_global_idle":                    {dto.MetricType_GAUGE, -2},
			"test_search_vector_requests_total":          {dto.MetricType_COUNTER, 0},
			"test_custom_events_total":                   {dto.MetricType_COUNTER, 5},
			"test_custom_temperature":                    {dto.MetricType_GAUGE, -1.25},
			"test_custom_already_total":                  {dto.MetricType_COUNTER, 6},
		}
		ch := make(chan prometheus.Metric, strings.Count(info, "\n"))
		conn := &queuedRedisConn{replies: []redisReply{{value: []byte(info)}}}
		e.extractModulesMetrics(ch, conn)
		close(ch)
		for m := range ch {
			// Desc.String uses the form Desc{fqName: "name", ...}.
			_, name, _ := strings.Cut(m.Desc().String(), `fqName: "`)
			name, _, _ = strings.Cut(name, `"`)
			expected, ok := want[name]
			if !ok {
				t.Errorf("scrape %d: unexpected or duplicate metric %q", scrape, name)
				continue
			}
			delete(want, name)

			var metric dto.Metric
			if err := m.Write(&metric); err != nil {
				t.Fatal(err)
			}
			if expected.kind == dto.MetricType_COUNTER {
				if metric.Counter == nil || metric.Counter.GetValue() != expected.val {
					t.Errorf("%s: want counter %v, got %s", name, expected.val, &metric)
				}
			} else if metric.Gauge == nil || metric.Gauge.GetValue() != expected.val {
				t.Errorf("%s: want gauge %v, got %s", name, expected.val, &metric)
			}
			if len(metric.Label) != 1 || metric.Label[0].GetName() != "instance_role" || metric.Label[0].GetValue() != "master" {
				t.Errorf("%s: want instance_role=master, got %v", name, metric.Label)
			}
		}
		if len(want) != 0 {
			t.Errorf("scrape %d: missing metrics %v", scrape, want)
		}
	}
}

// Gather the module metrics alongside the other collectors to exercise
// Prometheus' checks for conflicting names, help strings and types.
type moduleTestCollector struct {
	e    *Exporter
	info string
}

func (moduleTestCollector) Describe(chan<- *prometheus.Desc) {}

func (c moduleTestCollector) Collect(ch chan<- prometheus.Metric) {
	c.e.registerConstHistogram(ch, "commands_latencies_usec", 1, 10, map[float64]uint64{10: 1}, "get")
	c.e.registerConstSummary(ch, "latency_percentiles_usec", 1, 10, map[float64]float64{0.5: 10}, "get")
	conn := &queuedRedisConn{replies: []redisReply{{value: []byte(c.info)}}}
	c.e.extractModulesMetrics(ch, conn)
}

func TestModuleMetricCollisions(t *testing.T) {
	for _, tt := range []struct {
		name, namespace string
		collector       prometheus.Collector
		info            string
		want            []string
	}{
		{
			name:      "latency series",
			namespace: "redis",
			info: "commands_latencies_usec_bucket:1\n" +
				"commands_latencies_usec_sum:2\n" +
				"latency_percentiles_usec_sum:3\n" +
				"exporter_scrape_duration_seconds_sum:4\n" +
				"custom_jobs:5\n",
			want: []string{"redis_custom_jobs"},
		},
		{
			name: "redis only",
			info: "process_job_count:42\ngo_requests_cnt:10\ngo_memstats_alloc_bytes:5\n",
			want: []string{"process_job_total", "go_requests_total", "go_memstats_alloc_bytes"},
		},
		{
			name:      "process collector",
			collector: collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
			info:      "process_cpu_seconds_count:4\nprocess_job_count:42\ngo_requests_cnt:10\n",
			want:      []string{"process_job_total", "go_requests_total"},
		},
		{
			name:      "go namespace",
			namespace: "go",
			collector: collectors.NewGoCollector(),
			info:      "memstats_alloc_bytes:1\ngc_duration_seconds_sum:2\nrequests_cnt:10\n",
			want:      []string{"go_requests_total"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			reg := prometheus.NewRegistry()
			if tt.collector != nil {
				reg.MustRegister(tt.collector)
			}
			e, err := NewRedisExporter("", Options{
				Namespace:          tt.namespace,
				Registry:           reg,
				InclModulesMetrics: true,
				RedisMetricsOnly:   tt.collector == nil,
			})
			if err != nil {
				t.Fatal(err)
			}
			reg.MustRegister(moduleTestCollector{e, tt.info})
			families, err := reg.Gather()
			if err != nil {
				t.Fatal(err)
			}
			found := make(map[string]bool)
			for _, family := range families {
				found[family.GetName()] = true
			}
			for _, name := range tt.want {
				if !found[name] {
					t.Errorf("missing module metric %s", name)
				}
			}
		})
	}
}
