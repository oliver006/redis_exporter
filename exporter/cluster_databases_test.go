package exporter

import (
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/gomodule/redigo/redis"
	"github.com/mna/redisc"
)

func TestClusterDatabaseCount(t *testing.T) {
	for _, test := range []struct {
		name, info string
		config     map[string]string
		want       int
	}{
		{"redis", "redis_version:8.10.2\r\n", map[string]string{"databases": "16"}, 1},
		{"older-valkey", "valkey_version:8.1.0\r\n", nil, 1},
		{"configured", "valkey_version:9.0.0\r\n", map[string]string{"databases": "16", "cluster-databases": "4"}, 4},
		{"config-denied", "valkey_version:9.1.2\r\n# Keyspace\r\ndb3:keys=1,expires=0\r\n", nil, 4},
		{"empty", "valkey_version:9.1.2\r\n", nil, 1},
		{"future", "valkey_version:10.0.0\r\n", map[string]string{"cluster-databases": "8"}, 8},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := clusterDatabaseCount(test.info, test.config)
			if err != nil || got != test.want {
				t.Fatalf("clusterDatabaseCount() = %d, %v; want %d", got, err, test.want)
			}
		})
	}
	for _, value := range []string{"0", "-1", "invalid"} {
		if _, err := clusterDatabaseCount("valkey_version:9.0.0", map[string]string{"cluster-databases": value}); err == nil {
			t.Errorf("accepted invalid cluster-databases %q", value)
		}
	}
}

func TestValkeyClusterDatabases(t *testing.T) {
	uri := os.Getenv("TEST_VALKEY_CLUSTER_DATABASES_URI")
	if uri == "" {
		t.Skip("TEST_VALKEY_CLUSTER_DATABASES_URI is not set")
	}
	e := connectionTestExporter(t, uri)
	local, err := e.connectToRedis()
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()

	// Same names, different values and cardinalities in each DB, on every shard.
	keys := make([]string, 3)
	for i := 0; keys[0] == "" || keys[1] == "" || keys[2] == ""; i++ {
		key := fmt.Sprintf("cluster-db-test:{%d}:key", i)
		bucket := redisc.Slot(key) * len(keys) / redisc.HashSlots
		keys[bucket] = key
	}
	for _, db := range []int{0, 3} {
		c, err := e.connectToRedisClusterDatabase(db)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		for _, key := range keys {
			for _, name := range []string{key, key + ":stream"} {
				if _, err := c.Do("DEL", name); err != nil {
					t.Fatal(err)
				}
				defer c.Do("DEL", name)
			}
			if _, err := c.Do("SET", key, db+10); err != nil {
				t.Fatal(err)
			}
			for range db + 1 {
				if _, err := c.Do("XADD", key+":stream", "*", "field", "value"); err != nil {
					t.Fatal(err)
				}
			}
		}
	}

	var checks, streams []string
	for _, db := range []int{0, 3} {
		for _, key := range keys {
			checks = append(checks, fmt.Sprintf("db%d=%s", db, key))
			streams = append(streams, fmt.Sprintf("db%d=%s:stream", db, key))
		}
	}
	for _, configCommand := range []string{"CONFIG", "-"} {
		t.Run(configCommand, func(t *testing.T) {
			exporter, err := NewRedisExporter(uri, Options{
				Namespace: "test", IsCluster: true, ConfigCommandName: configCommand,
				CheckSingleKeys: strings.Join(checks, ","), CheckSingleStreams: strings.Join(streams, ","),
				CountKeys:      "db0=cluster-db-test:*,db3=cluster-db-test:*",
				CheckKeyGroups: `^(cluster%-db%-test):`, MaxDistinctKeyGroups: 10, CheckKeysBatchSize: 10,
				InclMetricsForEmptyDatabases: true,
				LuaScript:                    map[string][]byte{"db.lua": []byte(fmt.Sprintf(`return {"value", redis.call("GET", %q)}`, keys[0]))},
			})
			if err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(exporter)
			defer server.Close()
			body := downloadURL(t, server.URL+"/metrics")
			for _, db := range []int{0, 3} {
				for _, key := range keys {
					for _, want := range []string{
						fmt.Sprintf(`test_key_value{db="db%d",key="%s"} %d`, db, key, db+10),
						fmt.Sprintf(`test_stream_length{db="db%d",stream="%s:stream"} %d`, db, key, db+1),
					} {
						if !strings.Contains(body, want+"\n") {
							t.Errorf("missing %s", want)
						}
					}
				}
				// Each node owns two of the six keys. Whole-cluster counts would be 6.
				for _, want := range []string{
					fmt.Sprintf(`test_keys_count{db="db%d",key="cluster-db-test:*"} 2`, db),
					fmt.Sprintf(`test_key_group_count{db="db%d",key_group="cluster-db-test"} 2`, db),
				} {
					if !strings.Contains(body, want+"\n") {
						t.Errorf("missing node-local metric %s", want)
					}
				}
			}
			if !strings.Contains(body, `test_db_keys{db="db2"} 0`+"\n") {
				t.Error("missing empty database 2")
			}
			// Scans must not change the DB used by later collectors.
			if !strings.Contains(body, `test_script_values{filename="db.lua",key="value"} 10`+"\n") {
				t.Error("main scrape connection did not remain in database 0")
			}
		})
	}
	t.Run("node-local-patterns", func(t *testing.T) {
		exporter, err := NewRedisExporter(uri, Options{
			Namespace: "test", IsCluster: true, CheckKeysBatchSize: 1,
			// End key reads on a remote shard before stream-pattern scans.
			CheckKeys:    "db0=cluster-db-test:*:key,db3=cluster-db-test:*:key,db3=" + keys[2],
			CheckStreams: "db0=cluster-db-test:*,db3=cluster-db-test:*",
		})
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(exporter)
		defer server.Close()
		body := downloadURL(t, server.URL+"/metrics")
		for _, db := range []int{0, 3} {
			if want := fmt.Sprintf(`test_key_value{db="db%d",key="%s"} %d`, db, keys[0], db+10); !strings.Contains(body, want+"\n") {
				t.Errorf("missing local key %s", want)
			}
			for i, key := range keys {
				want := fmt.Sprintf(`test_stream_length{db="db%d",stream="%s:stream"} %d`, db, key, db+1)
				if got := strings.Contains(body, want+"\n"); got != (i == 0) {
					t.Errorf("stream %s present = %t; want %t", want, got, i == 0)
				}
			}
		}
	})

	t.Run("database-acl-and-config-denied", func(t *testing.T) {
		slots, err := redis.Values(local.Do("CLUSTER", "SLOTS"))
		if err != nil {
			t.Fatal(err)
		}
		for _, slot := range slots {
			fields, _ := redis.Values(slot, nil)
			node, _ := redis.Values(fields[2], nil)
			host, _ := redis.String(node[0], nil)
			port, _ := redis.Int(node[1], nil)
			admin, err := redis.Dial("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_, _ = admin.Do("ACL", "DELUSER", "cluster-db-test")
				_ = admin.Close()
			})
			if _, err := admin.Do("ACL", "SETUSER", "cluster-db-test", "reset", "on", ">test-password", "+@all", "~*", "resetdbs", "db=3", "-config"); err != nil {
				t.Fatal(err)
			}
		}
		exporter, err := NewRedisExporter(uri, Options{
			Namespace: "test", IsCluster: true, User: "cluster-db-test", Password: "test-password",
			CheckSingleKeys:    "db3=" + keys[0] + ",db0=" + keys[0] + ",db3=" + keys[2],
			CheckSingleStreams: "db3=" + keys[2] + ":stream",
			CheckKeyGroups:     `^(cluster%-db%-test):`, MaxDistinctKeyGroups: 10, CheckKeysBatchSize: 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(exporter)
		defer server.Close()
		body := downloadURL(t, server.URL+"/metrics")
		for _, want := range []string{
			fmt.Sprintf(`test_key_value{db="db3",key="%s"} 13`, keys[0]),
			fmt.Sprintf(`test_key_value{db="db3",key="%s"} 13`, keys[2]),
			fmt.Sprintf(`test_stream_length{db="db3",stream="%s:stream"} 4`, keys[2]),
			`test_key_group_count{db="db3",key_group="cluster-db-test"} 2`,
		} {
			if !strings.Contains(body, want+"\n") {
				t.Errorf("missing permitted metric %s", want)
			}
		}
		if strings.Contains(body, `test_key_value{db="db0"`) {
			t.Error("exported a key from a denied database")
		}

		// Bind the connection to the first shard, then follow MOVED to another
		// shard and back. Each new connection must select DB 3.
		c, err := exporter.connectToRedisClusterDatabase(3)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		for _, key := range []string{keys[0], keys[2], keys[0]} {
			if got, err := redis.Int(c.Do("GET", key)); err != nil || got != 13 {
				t.Fatalf("GET %s = %d, %v; want 13 from DB 3", key, got, err)
			}
		}

		// Deny SELECT only on the redirect target. The same GET must now fail.
		_, err = local.Do("GET", keys[2])
		moved := redisc.ParseRedir(err)
		if moved == nil || moved.Type != "MOVED" {
			t.Fatalf("GET %s: expected MOVED, got %v", keys[2], err)
		}
		target, err := redis.Dial("tcp", moved.Addr)
		if err != nil {
			t.Fatal(err)
		}
		defer target.Close()
		if _, err := target.Do("ACL", "SETUSER", "cluster-db-test", "-select"); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Do("GET", keys[2]); err == nil || !strings.Contains(err.Error(), "NOPERM") {
			t.Fatalf("redirected GET error = %v; want NOPERM", err)
		}
	})

	// A failed selection must not read the previously selected database or
	// emit a metric with a misleading DB label; a later valid DB must still work.
	e.options.IsCluster = true
	e.options.CheckSingleKeys = "db3=" + keys[0] + ",db4=" + keys[0] + ",db0=" + keys[0]
	server := httptest.NewServer(e)
	defer server.Close()
	body := downloadURL(t, server.URL+"/metrics")
	if strings.Contains(body, `db="db4"`) || !strings.Contains(body, fmt.Sprintf(`test_key_value{db="db0",key="%s"} 10`, keys[0])) {
		t.Fatalf("failed database selection leaked or prevented subsequent reads:\n%s", body)
	}
}
