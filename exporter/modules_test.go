package exporter

import (
	"fmt"
	"maps"
	"os"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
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

// Gather just the INFO MODULES response so we can check the exact series
// Prometheus receives, including duplicate names and label sets.
type moduleTestCollector struct {
	e    *Exporter
	info string
}

func (moduleTestCollector) Describe(chan<- *prometheus.Desc) {}

func (c moduleTestCollector) Collect(ch chan<- prometheus.Metric) {
	conn := &queuedRedisConn{replies: []redisReply{{value: []byte(c.info)}}}
	c.e.extractModulesMetrics(ch, conn)
}

func TestUnmappedModuleMetrics(t *testing.T) {
	const info = "# Modules\r\n" +
		"search_vector_registry_entry_cnt:4\r\n" + // Mapped gauge despite the suffix.
		"search_vector_registry_sharing_active:true\r\n" +
		"search_successful_requests_count:8\r\n" + // Mapped counter keeps _count.
		"search_successful_requests_count:9\r\n" + // Duplicate mapped field.
		"search_vector_requests_count:0\r\n" +
		"count:7\n" + // Adding the prefix must not change the inferred type.
		"custom-events_cnt:5\r\ncustom_events_total:9\r\n" + // Same final name, first wins.
		"custom_temperature:-1.25\ncustom_already_total:6\n" +
		"exporter_scrapes_total:1\ncommands_latencies_usec_sum:2\ngo_requests_cnt:3\n" +
		"info:1\nfork_in_progress:1\nfork_last_cow_size:2\n" + // Existing module_* names.
		"search_failure_requests_count:-1\nsearch_number_of_indexes:NaN\n" +
		"custom_negative_count:-1\ncustom_nan:NaN\ncustom_inf_total:+Inf\n" +
		"custom_server:host=localhost,status=healthy\ncustom_healthy:true\n"

	type sample struct {
		kind  dto.MetricType
		value float64
	}
	for _, ns := range []string{"redis", ""} {
		e, err := NewRedisExporter("", Options{Namespace: ns, AppendInstanceRoleLabel: true})
		if err != nil {
			t.Fatal(err)
		}
		e.instanceRole = "master"
		reg := prometheus.NewRegistry()
		reg.MustRegister(moduleTestCollector{e, info})
		prefix := ns
		if ns != "" {
			prefix += "_"
		}
		want := map[string]sample{
			prefix + "search_vector_registry_entry_count":    {dto.MetricType_GAUGE, 4},
			prefix + "search_vector_registry_sharing_active": {dto.MetricType_GAUGE, 1},
			prefix + "search_successful_requests_count":      {dto.MetricType_COUNTER, 8},
			prefix + "module_search_vector_requests_total":   {dto.MetricType_COUNTER, 0},
			prefix + "module_count":                          {dto.MetricType_GAUGE, 7},
			prefix + "module_custom_events_total":            {dto.MetricType_COUNTER, 5},
			prefix + "module_custom_temperature":             {dto.MetricType_GAUGE, -1.25},
			prefix + "module_custom_already_total":           {dto.MetricType_COUNTER, 6},
			prefix + "module_exporter_scrapes_total":         {dto.MetricType_COUNTER, 1},
			prefix + "module_commands_latencies_usec_sum":    {dto.MetricType_GAUGE, 2},
			prefix + "module_go_requests_total":              {dto.MetricType_COUNTER, 3},
		}
		for scrape := range 2 {
			families, err := reg.Gather()
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]sample{}
			for _, family := range families {
				m := family.Metric[0]
				if len(m.Label) != 1 || m.Label[0].GetName() != "instance_role" || m.Label[0].GetValue() != "master" {
					t.Errorf("%s: want instance_role=master, got %v", family.GetName(), m.Label)
				}
				value := m.GetGauge().GetValue()
				if family.GetType() == dto.MetricType_COUNTER {
					value = m.GetCounter().GetValue()
				}
				got[family.GetName()] = sample{family.GetType(), value}
			}
			if !maps.Equal(got, want) {
				t.Errorf("scrape %d: got %v, want %v", scrape, got, want)
			}
		}
	}
}
