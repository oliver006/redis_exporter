package exporter

import (
	"cmp"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestHTTPScrapeMetricsEndpoints(t *testing.T) {
	addr := requireTestURI(t, "TEST_REDIS_URI")
	pwdAddr := requireTestURI(t, "TEST_PWD_REDIS_URI")

	setupTestKeys(t, addr)
	defer deleteTestKeys(t, addr)
	setupTestKeys(t, pwdAddr)
	defer deleteTestKeys(t, pwdAddr)

	csk := dbNumStrFull + "=" + url.QueryEscape(testKeys[0]) // check-single-keys
	css := dbNumStrFull + "=" + TestKeyNameStream            // check-single-streams
	cntk := dbNumStrFull + "=" + testKeys[0] + "*"           // count-keys

	u, err := url.Parse(addr)
	if err != nil {
		t.Fatalf("url.Parse() err: %s", err)
	}

	testRedisIPAddress := ""
	testRedisHostname := u.Hostname()

	if testRedisHostname == "localhost" {
		testRedisIPAddress = "127.0.0.1"
	} else {
		ips, err := net.LookupIP(testRedisHostname)
		if err != nil {
			t.Fatalf("Could not get IP address: %s", err)
		}
		if len(ips) == 0 {
			t.Fatal("No IP addresses found")
		}
		testRedisIPAddress = ips[0].String()
	}

	testRedisIPAddress = fmt.Sprintf("%s:%s", testRedisIPAddress, u.Port())
	testRedisHostname = fmt.Sprintf("%s:%s", testRedisHostname, u.Port())

	t.Logf("testRedisIPAddress: %s", testRedisIPAddress)
	t.Logf("testRedisHostname: %s", testRedisHostname)

	for _, tst := range []struct {
		name     string
		addr     string
		ck       string
		csk      string
		cs       string
		scrapeCs string
		css      string
		cntk     string
		pwd      string
		scrape   bool
		target   string

		wantStatusCode int
	}{
		{name: "ip-addr", addr: testRedisIPAddress, csk: csk, css: css, cntk: cntk},
		{name: "hostname", addr: testRedisHostname, csk: csk, css: css, cntk: cntk},

		{name: "check-keys", addr: addr, ck: csk, cs: css, cntk: cntk},
		{name: "check-single-keys", addr: addr, csk: csk, css: css, cntk: cntk},

		{name: "addr-no-prefix", addr: strings.TrimPrefix(addr, "redis://"), csk: csk, css: css, cntk: cntk},

		{name: "scrape-target-no-prefix", scrape: true, target: strings.TrimPrefix(addr, "redis://"), ck: csk, cs: css, cntk: cntk},
		{name: "scrape-broken-target", wantStatusCode: http.StatusBadRequest, scrape: true, target: "://nope"},
		{name: "scrape-broken-target2", wantStatusCode: http.StatusBadRequest, scrape: true, target: addr + "-", csk: csk, css: css, cntk: cntk},
		{name: "scrape-broken-cs", wantStatusCode: http.StatusBadRequest, scrape: true, target: addr, scrapeCs: "1=2=3=4"},

		{name: "scrape-ck", scrape: true, target: addr, ck: csk, scrapeCs: css, cntk: cntk},
		{name: "scrape-csk", scrape: true, target: addr, csk: csk, css: css, cntk: cntk},

		{name: "scrape-pwd-ck", pwd: "redis-password", scrape: true, target: pwdAddr, ck: csk, scrapeCs: css, cntk: cntk},
		{name: "scrape-pwd-csk", pwd: "redis-password", scrape: true, target: pwdAddr, csk: csk, scrapeCs: css, cntk: cntk},

		{name: "error-scrape-no-target", wantStatusCode: http.StatusBadRequest, scrape: true, target: ""},
	} {
		t.Run(tst.name, func(t *testing.T) {
			e := newTestExporter(t, tst.addr, Options{
				Namespace:          "test",
				Password:           tst.pwd,
				CheckSingleKeys:    tst.csk,
				CheckKeys:          tst.ck,
				CheckSingleStreams: tst.css,
				CheckStreams:       tst.cs,
				CountKeys:          tst.cntk,
				CheckKeysBatchSize: 1000,
				LuaScript: map[string][]byte{
					"test.lua": []byte(`return {"a", "11", "b", "12", "c", "13"}`),
				},
			})
			ts := httptest.NewServer(e)
			defer ts.Close()

			u := ts.URL + "/metrics"
			if tst.scrape {
				v := url.Values{}
				v.Add("target", tst.target)
				v.Add("check-single-keys", tst.csk)
				v.Add("check-keys", tst.ck)
				v.Add("check-streams", tst.scrapeCs)
				v.Add("check-single-streams", tst.css)
				v.Add("count-keys", tst.cntk)
				u = ts.URL + "/scrape?" + v.Encode()
			}

			wantStatus := cmp.Or(tst.wantStatusCode, http.StatusOK)
			body := downloadURL(t, u, wantStatus)
			if wantStatus != http.StatusOK {
				return
			}
			wants := []string{
				// metrics
				`test_connected_clients`,
				`test_commands_processed_total`,
				`test_instance_info`,

				"db_keys",
				"db_avg_ttl_seconds",
				"cpu_sys_seconds_total",
				"loading_dump_file", // testing renames
				"config_maxmemory",  // testing config extraction
				"config_maxclients", // testing config extraction
				"slowlog_length",
				"slowlog_last_id",
				"start_time_seconds",
				"uptime_in_seconds",

				// labels and label values
				`redis_mode`,
				`cmd="config`,
				"maxmemory_policy",

				`test_script_value`, // lua script

				`test_key_size{db="db11",key="` + testKeys[0] + `"} 7`,
				`test_key_value{db="db11",key="` + testKeys[0] + `"} 1234.56`,

				`test_keys_count{db="db11",key="` + testKeys[0] + `*"} 1`,

				`test_db_keys{db="db11"} `,
				`test_db_keys_expiring{db="db11"} `,
				// streams
				`stream_length`,
				`stream_groups`,
				`stream_radix_tree_keys`,
				`stream_radix_tree_nodes`,
				`stream_group_consumers`,
				`stream_group_messages_pending`,
				`stream_group_consumer_messages_pending`,
				`stream_group_consumer_idle_seconds`,
				`test_up 1`,
			}

			for _, want := range wants {
				if !strings.Contains(body, want) {
					t.Errorf("url: %s    want metrics to include %q, have:\n%s", u, want, body)
					break
				}
			}
		})
	}
}

func TestSimultaneousMetricsHttpRequests(t *testing.T) {
	addr := requireTestURI(t, "TEST_REDIS_URI")
	var paths []string
	for _, target := range []struct {
		uri       string
		checkKeys bool
	}{
		{addr, true},
		{requireTestURI(t, "TEST_REDIS7_URI"), true},
		{requireTestURI(t, "TEST_VALKEY9_URI"), true},
		{requireTestURI(t, "TEST_KEYDB01_URI"), true},
		{requireTestURI(t, "TEST_KEYDB02_URI"), true},
		{requireTestURI(t, "TEST_REDIS5_URI"), true},
		{requireTestURI(t, "TEST_REDIS6_URI"), true},
		{requireTestURI(t, "TEST_VALKEY9_BUNDLE_URI"), true},
		// These targets don't support SELECT for the test database.
		{requireTestURI(t, "TEST_VALKEY_CLUSTER_MASTER_URI"), false},
		{requireTestURI(t, "TEST_VALKEY_CLUSTER_SLAVE_URI"), false},
		{requireTestURI(t, "TEST_TILE38_URI"), false},
	} {
		q := url.Values{"target": {target.uri}}
		if target.checkKeys {
			q.Set("check-single-keys", dbNumStrFull+"="+url.QueryEscape(testKeys[0]))
		}
		paths = append(paths, "/scrape?"+q.Encode())
	}

	setupTestKeys(t, addr)
	defer deleteTestKeys(t, addr)

	e := newTestExporter(t, "", Options{Namespace: "test"})
	ts := httptest.NewServer(e)
	defer ts.Close()

	wants := []string{"test_connected_clients", "test_commands_processed_total", "test_instance_info", "test_up 1"}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			for range 100 {
				u := ts.URL + paths[rand.Intn(len(paths))]
				body := downloadURL(t, u, http.StatusOK)
				for _, want := range wants {
					if !strings.Contains(body, want) {
						t.Errorf("GET %s missing %q in scrape response:\n%s", u, want, body)
						return
					}
				}
			}
		})
	}
	wg.Wait()
}

func TestHttpHandlers(t *testing.T) {
	e := newTestExporter(t, "", Options{Namespace: "test"})
	ts := httptest.NewServer(e)
	defer ts.Close()

	for _, tst := range []struct {
		path string
		want string
	}{
		{
			path: "/",
			want: `<head><title>Redis Exporter `,
		},
		{
			path: "/health",
			want: `ok`,
		},
	} {
		t.Run(fmt.Sprintf("path: %s", tst.path), func(t *testing.T) {
			body := downloadURL(t, ts.URL+tst.path, http.StatusOK)
			if !strings.Contains(body, tst.want) {
				t.Fatalf(`error, expected string "%s" in body, got body: \n\n%s`, tst.want, body)
			}
		})
	}
}

func TestDiscoverClusterNodesInvalidAddress(t *testing.T) {
	e := newTestExporter(t, "redis://:s3cret/pw@localhost:6379", Options{IsCluster: true})
	w := httptest.NewRecorder()
	e.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/discover-cluster-nodes", nil))
	if w.Code != http.StatusInternalServerError {
		t.Errorf("status = %d; want %d", w.Code, http.StatusInternalServerError)
	}
	if got, want := w.Body.String(), "Couldn't connect to redis cluster: invalid redis address: invalid port\n"; got != want {
		t.Errorf("body = %q; want %q", got, want)
	}
}

func TestHttpDiscoverClusterNodesHandlers(t *testing.T) {
	clusterAddr := requireTestURI(t, "TEST_VALKEY_CLUSTER_MASTER_URI")
	nonClusterAddr := requireTestURI(t, "TEST_REDIS_URI")
	const unavailable = "The discovery endpoint is only available on a redis cluster"
	const unreachable = "doesnt-exist:9876"

	for _, tt := range []struct {
		addr      string
		isCluster bool
		status    int
		want      []string
	}{
		{clusterAddr, true, http.StatusOK, []string{
			"redis://127.0.0.1:7000",
			"redis://127.0.0.1:7001",
			"redis://127.0.0.1:7002",
		}},
		{clusterAddr, false, http.StatusBadRequest, []string{unavailable}},
		{nonClusterAddr, false, http.StatusBadRequest, []string{unavailable}},
		{nonClusterAddr, true, http.StatusInternalServerError, []string{"Couldn't connect to redis cluster: cluster refresh failed"}},
		{unreachable, false, http.StatusBadRequest, []string{unavailable}},
		{unreachable, true, http.StatusInternalServerError, []string{"Couldn't connect to redis cluster: cluster refresh failed: redisc: all nodes failed"}},
	} {
		t.Run(fmt.Sprintf("%s/cluster=%t", tt.addr, tt.isCluster), func(t *testing.T) {
			e := newTestExporter(t, tt.addr, Options{Namespace: "test", IsCluster: tt.isCluster})
			ts := httptest.NewServer(e)
			defer ts.Close()

			body := downloadURL(t, ts.URL+"/discover-cluster-nodes", tt.status)
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("missing %q in discovery response: %s", want, body)
				}
			}
		})
	}
}

func TestReloadHandlers(t *testing.T) {
	for _, tt := range []struct {
		name   string
		file   string
		status int
		want   string
	}{
		{"valid", samplePwdFile, http.StatusOK, "ok"},
		{"unspecified", "", http.StatusBadRequest, "There is no pwd file specified\n"},
		{"malformed", samplePwdFile + "-malformed", http.StatusInternalServerError, "failed to reload passwords file: unexpected end of JSON input\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newTestExporter(t, "", Options{Namespace: "test", RedisPwdFile: tt.file})
			ts := httptest.NewServer(e)
			defer ts.Close()

			if body := downloadURL(t, ts.URL+"/-/reload", tt.status); body != tt.want {
				t.Errorf("reload returned %q, want %q", body, tt.want)
			}
		})
	}
}

func TestIsBasicAuthConfigured(t *testing.T) {
	tests := []struct {
		name     string
		username string
		password string
		want     bool
	}{
		{
			name:     "no credentials configured",
			username: "",
			password: "",
			want:     false,
		},
		{
			name:     "only username configured",
			username: "user",
			password: "",
			want:     false,
		},
		{
			name:     "only password configured",
			username: "",
			password: "pass",
			want:     false,
		},
		{
			name:     "both credentials configured",
			username: "user",
			password: "pass",
			want:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newTestExporter(t, "", Options{
				BasicAuthUsername: tt.username,
				BasicAuthPassword: tt.password,
			})

			if got := e.isBasicAuthConfigured(); got != tt.want {
				t.Errorf("isBasicAuthConfigured() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestVerifyBasicAuth(t *testing.T) {
	tests := []struct {
		name           string
		configUser     string
		configPass     string
		configHashPass string
		providedUser   string
		providedPass   string
		authHeaderSet  bool
		wantErr        bool
		wantErrString  string
	}{
		{
			name:          "no auth configured - no credentials provided",
			configUser:    "",
			configPass:    "",
			providedUser:  "",
			providedPass:  "",
			authHeaderSet: false,
			wantErr:       false,
		},
		{
			name:          "auth configured - no auth header",
			configUser:    "user",
			configPass:    "pass",
			providedUser:  "",
			providedPass:  "",
			authHeaderSet: false,
			wantErr:       true,
			wantErrString: "Unauthorized",
		},
		{
			name:          "auth configured - correct credentials",
			configUser:    "user",
			configPass:    "pass",
			providedUser:  "user",
			providedPass:  "pass",
			authHeaderSet: true,
			wantErr:       false,
		},
		{
			name:          "auth configured - wrong username",
			configUser:    "user",
			configPass:    "pass",
			providedUser:  "wronguser",
			providedPass:  "pass",
			authHeaderSet: true,
			wantErr:       true,
			wantErrString: "Unauthorized",
		},
		{
			name:          "auth configured - wrong password",
			configUser:    "user",
			configPass:    "pass",
			providedUser:  "user",
			providedPass:  "wrongpass",
			authHeaderSet: true,
			wantErr:       true,
			wantErrString: "Unauthorized",
		},
		{
			name:           "auth configured with hash password - correct credentials",
			configUser:     "user",
			configHashPass: "$2b$12$slCbgjdTTCEZKRvp7fEd3exTXLqvq43kr3bZ6cGUfVLGJTC18SNJO",
			providedUser:   "user",
			providedPass:   "pass",
			authHeaderSet:  true,
			wantErr:        false,
		},
		{
			name:           "auth configured with hash password - wrong username",
			configUser:     "user",
			configHashPass: "$2b$12$slCbgjdTTCEZKRvp7fEd3exTXLqvq43kr3bZ6cGUfVLGJTC18SNJO",
			providedUser:   "wronguser",
			providedPass:   "pass",
			authHeaderSet:  true,
			wantErr:        true,
			wantErrString:  "Unauthorized",
		},
		{
			name:           "auth configured with hash password - wrong password",
			configUser:     "user",
			configHashPass: "$2b$12$slCbgjdTTCEZKRvp7fEd3exTXLqvq43kr3bZ6cGUfVLGJTC18SNJO",
			providedUser:   "user",
			providedPass:   "wrongpass",
			authHeaderSet:  true,
			wantErr:        true,
			wantErrString:  "Unauthorized",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newTestExporter(t, "", Options{
				BasicAuthUsername:     tt.configUser,
				BasicAuthPassword:     tt.configPass,
				BasicAuthHashPassword: tt.configHashPass,
			})

			err := e.verifyBasicAuth(tt.providedUser, tt.providedPass, tt.authHeaderSet)

			if (err != nil) != tt.wantErr {
				t.Errorf("verifyBasicAuth() error = %v, wantErr %v", err, tt.wantErr)
				return
			}

			if err != nil && err.Error() != tt.wantErrString {
				t.Errorf("verifyBasicAuth() error = %v, wantErrString %v", err, tt.wantErrString)
			}
		})
	}
}

func TestBasicAuth(t *testing.T) {
	addr := requireTestURI(t, "TEST_REDIS_URI")
	tests := []struct {
		name               string
		username           string
		password           string
		configUsername     string
		configPassword     string
		configHashPassword string
		wantStatusCode     int
	}{
		{
			name:           "No auth configured - no credentials provided",
			username:       "",
			password:       "",
			configUsername: "",
			configPassword: "",
			wantStatusCode: http.StatusOK,
		},
		{
			name:           "Auth configured - correct credentials",
			username:       "testuser",
			password:       "testpass",
			configUsername: "testuser",
			configPassword: "testpass",
			wantStatusCode: http.StatusOK,
		},
		{
			name:           "Auth configured - wrong username",
			username:       "wronguser",
			password:       "testpass",
			configUsername: "testuser",
			configPassword: "testpass",
			wantStatusCode: http.StatusUnauthorized,
		},
		{
			name:           "Auth configured - wrong password",
			username:       "testuser",
			password:       "wrongpass",
			configUsername: "testuser",
			configPassword: "testpass",
			wantStatusCode: http.StatusUnauthorized,
		},
		{
			name:           "Auth configured - no credentials provided",
			username:       "",
			password:       "",
			configUsername: "testuser",
			configPassword: "testpass",
			wantStatusCode: http.StatusUnauthorized,
		},
		{
			name:               "Auth configured with hash password - correct credentials",
			username:           "testuser",
			password:           "testpass",
			configUsername:     "testuser",
			configHashPassword: "$2b$12$6LXQAFSyKb4lP67Zrk7rtOTyXhpomZZAQbRmvj90mCJ0Lgs3jTmhi",
			wantStatusCode:     http.StatusOK,
		},
		{
			name:               "Auth configured with hash password - wrong password",
			username:           "testuser",
			password:           "wrongpass",
			configUsername:     "testuser",
			configHashPassword: "$2b$12$6LXQAFSyKb4lP67Zrk7rtOTyXhpomZZAQbRmvj90mCJ0Lgs3jTmhi",
			wantStatusCode:     http.StatusUnauthorized,
		},
		{
			name:               "Auth configured with hash password - wrong username",
			username:           "wronguser",
			password:           "testpass",
			configUsername:     "testuser",
			configHashPassword: "$2b$12$6LXQAFSyKb4lP67Zrk7rtOTyXhpomZZAQbRmvj90mCJ0Lgs3jTmhi",
			wantStatusCode:     http.StatusUnauthorized,
		},
		{
			name:               "Auth configured with hash password - no credentials provided",
			username:           "",
			password:           "",
			configUsername:     "testuser",
			configHashPassword: "$2b$12$6LXQAFSyKb4lP67Zrk7rtOTyXhpomZZAQbRmvj90mCJ0Lgs3jTmhi",
			wantStatusCode:     http.StatusUnauthorized,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newTestExporter(t, addr, Options{
				Namespace:             "test",
				BasicAuthUsername:     tt.configUsername,
				BasicAuthPassword:     tt.configPassword,
				BasicAuthHashPassword: tt.configHashPassword,
			})
			ts := httptest.NewServer(e)
			defer ts.Close()

			client := &http.Client{}
			req, err := http.NewRequest("GET", ts.URL+"/metrics", nil)
			if err != nil {
				t.Fatalf("Failed to create request: %v", err)
			}

			if tt.username != "" || tt.password != "" {
				req.SetBasicAuth(tt.username, tt.password)
			}

			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("Failed to send request: %v", err)
			}
			defer resp.Body.Close()

			if resp.StatusCode != tt.wantStatusCode {
				t.Errorf("Expected status code %d, got %d", tt.wantStatusCode, resp.StatusCode)
			}

			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("Failed to read response body: %v", err)
			}

			if tt.wantStatusCode == http.StatusOK {
				if !strings.Contains(string(body), "test_up") {
					t.Errorf("Expected body to contain 'test_up', got: %s", string(body))
				}
			} else {
				if !strings.Contains(resp.Header.Get("WWW-Authenticate"), "Basic realm=\"redis-exporter") {
					t.Errorf("Expected WWW-Authenticate header, got: %s", resp.Header.Get("WWW-Authenticate"))
				}
			}
		})
	}
}

func scrapeMetrics(t *testing.T, e *Exporter) string {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	w := httptest.NewRecorder()
	e.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /metrics returned HTTP %d: %s", w.Code, w.Body)
	}
	return w.Body.String()
}

func downloadURL(t *testing.T, u string, wantStatus int) string {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Error(err)
		return ""
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Error(err)
		return ""
	}
	if resp.StatusCode != wantStatus {
		t.Errorf("GET %s returned HTTP %d, want %d: %s", u, resp.StatusCode, wantStatus, body)
	}
	return string(body)
}

func TestScrapeEndpointDisabled(t *testing.T) {
	e := newTestExporter(t, "", Options{
		Namespace:             "test",
		DisableScrapeEndpoint: true,
	})
	ts := httptest.NewServer(e)
	defer ts.Close()

	downloadURL(t, ts.URL+"/scrape", http.StatusNotFound)
}

func TestUnknownPathReturns404(t *testing.T) {
	e := newTestExporter(t, "", Options{
		Namespace: "test",
	})
	ts := httptest.NewServer(e)
	defer ts.Close()

	paths := []string{
		"/nonexistent",
		"/foo/bar",
		"/metrics2",
		"/scrape2",
		"/admin",
	}

	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			downloadURL(t, ts.URL+path, http.StatusNotFound)
		})
	}
}

func TestValidateBasicAuthPassword(t *testing.T) {
	tests := []struct {
		name               string
		configHashPassword string
		configPassword     string
		inputPassword      string
		expectStatus       bool
	}{
		{
			name:           "Valid password",
			configPassword: "password",
			inputPassword:  "password",
			expectStatus:   true,
		}, {
			name:           "Invalid password",
			configPassword: "password",
			inputPassword:  "wrongpassword",
			expectStatus:   false,
		},
		{
			name:               "Valid  hash password",
			configHashPassword: "$2b$12$ODSJd0tmxY7H/adgD7R5SO43d8nmhUsa8OM6Weo7VFs3MbrsEY7tu",
			inputPassword:      "password",
			expectStatus:       true,
		},
		{
			name:               "Invalid bcrypt hash",
			configHashPassword: "$2b$12$ODSJd0tmxY7H/adgD7R5SO43d8nmhUsa8OM6Weo7VFs3MbrsEY7tu",
			inputPassword:      "wrongpassword",
			expectStatus:       false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := &Exporter{
				options: Options{
					BasicAuthHashPassword: tt.configHashPassword,
					BasicAuthPassword:     tt.configPassword,
				},
			}
			st := e.validateBasicAuthPassword(tt.inputPassword)
			if st != tt.expectStatus {
				t.Errorf("Expected error: %v, got: %v", tt.expectStatus, st)
			}
		})
	}
}

func TestApplyScrapeQueryOptions(t *testing.T) {
	for _, tst := range []struct {
		name  string
		start Options
		query string
		want  Options
	}{
		{
			name:  "dashes",
			query: "check-keys=a*&check-single-keys=b&check-streams=c*&check-single-streams=d&count-keys=e*&tls-server-name=redis.local",
			want:  Options{CheckKeys: "a*", CheckSingleKeys: "b", CheckStreams: "c*", CheckSingleStreams: "d", CountKeys: "e*", TLSServerName: "redis.local"},
		},
		{
			name:  "underscores",
			query: "check_keys=a*&check_single_keys=b&check_streams=c*&check_single_streams=d&count_keys=e*&tls_server_name=redis.local",
			want:  Options{CheckKeys: "a*", CheckSingleKeys: "b", CheckStreams: "c*", CheckSingleStreams: "d", CountKeys: "e*", TLSServerName: "redis.local"},
		},
		{
			name:  "dashes win for the check options, underscores for tls_server_name",
			query: "check-single-keys=dash&check_single_keys=underscore&tls_server_name=underscore&tls-server-name=dash",
			want:  Options{CheckSingleKeys: "dash", TLSServerName: "underscore"},
		},
		{
			name:  "empty values keep the exporter options",
			start: Options{CheckSingleKeys: "default", CountKeys: "default"},
			query: "check_single_keys=&count-keys=",
			want:  Options{CheckSingleKeys: "default", CountKeys: "default"},
		},
	} {
		t.Run(tst.name, func(t *testing.T) {
			q, err := url.ParseQuery(tst.query)
			if err != nil {
				t.Fatalf("ParseQuery: %s", err)
			}
			opts := tst.start
			applyScrapeQueryOptions(&opts, q)
			if !reflect.DeepEqual(opts, tst.want) {
				t.Errorf("got %+v, want %+v", opts, tst.want)
			}
		})
	}
}
