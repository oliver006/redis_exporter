package exporter

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

func TestCreateClientTLSConfig(t *testing.T) {
	for _, test := range []struct {
		name          string
		options       Options
		expectSuccess bool
		serverName    string
	}{
		// positive tests
		{"no_options", Options{}, true, ""},
		{"skip_verificaton", Options{
			SkipTLSVerification: true}, true, ""},
		{"server_name", Options{
			TLSServerName: "redis.example.test"}, true, "redis.example.test"},
		{"load_client_keypair", Options{
			ClientCertFile: "../contrib/tls/redis.crt",
			ClientKeyFile:  "../contrib/tls/redis.key"}, true, ""},
		{"load_ca_cert", Options{
			CaCertFile: "../contrib/tls/ca.crt"}, true, ""},
		{"load_system_certs", Options{}, true, ""},

		// negative tests
		{"nonexisting_client_files", Options{
			ClientCertFile: "/nonexisting/file",
			ClientKeyFile:  "/nonexisting/file"}, false, ""},
		{"nonexisting_ca_file", Options{
			CaCertFile: "/nonexisting/file"}, false, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			e, err := NewRedisExporter("", test.options)
			if err != nil {
				t.Fatalf("NewRedisExporter() err: %s", err)
			}

			tlsConfig, err := e.CreateClientTLSConfig()
			if test.expectSuccess && err != nil {
				t.Errorf("Expected success for test: %s, got err: %s", test.name, err)
				return
			}
			if !test.expectSuccess && err == nil {
				t.Errorf("Expected failure for test: %s", test.name)
				return
			}
			if test.serverName != "" && tlsConfig.ServerName != test.serverName {
				t.Errorf("CreateClientTLSConfig() ServerName = %q, want %q", tlsConfig.ServerName, test.serverName)
			}
		})
	}
}

func TestTLSServerNameSentInClientHello(t *testing.T) {
	// Only the TLS handshake is needed to check SNI.
	server := httptest.NewUnstartedServer(nil)
	server.TLS = &tls.Config{
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			if hello.ServerName != "redis.example.test" {
				t.Errorf("unexpected TLS server name %q", hello.ServerName)
			}
			return nil, nil
		},
	}
	server.StartTLS()
	defer server.Close()

	e, err := NewRedisExporter("rediss://"+server.Listener.Addr().String(), Options{
		TLSServerName:       "redis.example.test",
		SkipTLSVerification: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.connectToRedis()
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
}

func redisTLSFixtureByIP(t *testing.T) (string, Options) {
	t.Helper()
	uri := os.Getenv("TEST_REDIS7_TLS_URI")
	if uri == "" {
		t.Skip("TEST_REDIS7_TLS_URI is not set")
	}
	// The test certificate is valid for localhost only. Connecting by IP
	// therefore requires an explicit TLS server name.
	return strings.Replace(uri, "://localhost:", "://127.0.0.1:", 1), Options{
		Namespace:          "test",
		CaCertFile:         "../contrib/tls/ca.crt",
		ClientCertFile:     "../contrib/tls/redis.crt",
		ClientKeyFile:      "../contrib/tls/redis.key",
		ConnectionTimeouts: time.Second,
	}
}

func TestTLSServerNameAllowsVerifiedMetricsScrapeByIP(t *testing.T) {
	uri, opts := redisTLSFixtureByIP(t)
	opts.TLSServerName = "localhost"
	e, err := NewRedisExporter(uri, opts)
	if err != nil {
		t.Fatal(err)
	}
	requireConnectionTestScrape(t, e, "1", `test_exporter_last_scrape_error{err=""} 0`)
}

func TestTLSServerNameScrapeEndpointOverride(t *testing.T) {
	uri, opts := redisTLSFixtureByIP(t)
	opts.TLSServerName = "wrong.redis.example.test"
	e, err := NewRedisExporter("", opts)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(e)
	defer ts.Close()

	for _, param := range []string{"tls_server_name", "tls-server-name"} {
		t.Run(param, func(t *testing.T) {
			v := url.Values{"target": {uri}, param: {"localhost"}}
			statusCode, body := downloadURLWithStatusCode(t, ts.URL+"/scrape?"+v.Encode())
			if statusCode != http.StatusOK || !strings.Contains(body, "\ntest_up 1\n") ||
				!strings.Contains(body, `test_exporter_last_scrape_error{err=""} 0`) {
				t.Fatalf("expected successful scrape, got HTTP %d:\n%s", statusCode, body)
			}
		})
	}
}

func TestVerifiedIPTargetFailsWithoutTLSServerName(t *testing.T) {
	uri, opts := redisTLSFixtureByIP(t)
	e, err := NewRedisExporter(uri, opts)
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.connectToRedis()
	if err == nil {
		c.Close()
		t.Fatal("connected by IP without a TLS server name")
	}
	var hostnameErr x509.HostnameError
	if !errors.As(err, &hostnameErr) {
		t.Fatalf("connectToRedis() error = %q, want certificate hostname mismatch", err)
	}
}

func TestRedisAndValkeyTLSSchemes(t *testing.T) {
	for _, host := range []string{
		os.Getenv("TEST_REDIS7_TLS_URI"),
		os.Getenv("TEST_VALKEY9_TLS_URI"),
	} {
		t.Run(host, func(t *testing.T) {
			if host == "" {
				t.Skip("missing TLS Redis test URI")
			}

			e, _ := NewRedisExporter(host,
				Options{
					SkipTLSVerification: true,
					ClientCertFile:      "../contrib/tls/redis.crt",
					ClientKeyFile:       "../contrib/tls/redis.key",
				},
			)
			c, err := e.connectToRedis()
			if err != nil {
				t.Fatalf("connectToRedis() err: %s", err)
			}

			if _, err := c.Do("PING", ""); err != nil {
				t.Errorf("PING err: %s", err)
			}

			c.Close()

			chM := make(chan prometheus.Metric)
			go func() {
				e.Collect(chM)
				close(chM)
			}()

			tsts := []struct {
				in    string
				found bool
			}{
				{in: "db_keys"},
				{in: "commands_total"},
				{in: "total_connections_received"},
				{in: "used_memory"},
			}
			for m := range chM {
				desc := m.Desc().String()
				for i := range tsts {
					if strings.Contains(desc, tsts[i].in) {
						tsts[i].found = true
					}
				}
			}

		})
	}
}

func TestCreateServerTLSConfig(t *testing.T) {
	e, err := NewRedisExporter("", Options{Namespace: "test"})
	if err != nil {
		t.Fatalf("NewRedisExporter() err: %s", err)
	}

	// positive tests
	_, err = e.CreateServerTLSConfig("../contrib/tls/redis.crt", "../contrib/tls/redis.key", "", "TLS1.1")
	if err != nil {
		t.Errorf("CreateServerTLSConfig() err: %s", err)
	}
	_, err = e.CreateServerTLSConfig("../contrib/tls/redis.crt", "../contrib/tls/redis.key", "../contrib/tls/ca.crt", "TLS1.0")
	if err != nil {
		t.Errorf("CreateServerTLSConfig() err: %s", err)
	}

	// negative tests
	_, err = e.CreateServerTLSConfig("/nonexisting/file", "/nonexisting/file", "", "TLS1.1")
	if err == nil {
		t.Errorf("Expected CreateServerTLSConfig() to fail")
	}
	_, err = e.CreateServerTLSConfig("/nonexisting/file", "/nonexisting/file", "/nonexisting/file", "TLS1.2")
	if err == nil {
		t.Errorf("Expected CreateServerTLSConfig() to fail")
	}
	_, err = e.CreateServerTLSConfig("../contrib/tls/redis.crt", "../contrib/tls/redis.key", "/nonexisting/file", "TLS1.3")
	if err == nil {
		t.Errorf("Expected CreateServerTLSConfig() to fail")
	}
	_, err = e.CreateServerTLSConfig("../contrib/tls/redis.crt", "../contrib/tls/redis.key", "../contrib/tls/ca.crt", "TLSX")
	if err == nil {
		t.Errorf("Expected CreateServerTLSConfig() to fail")
	}
}

func TestCreateServerTLSConfigMinVersionWithClientCA(t *testing.T) {
	e, err := NewRedisExporter("", Options{Namespace: "test"})
	if err != nil {
		t.Fatalf("NewRedisExporter() err: %s", err)
	}

	for _, tst := range []struct {
		minVersionString string
		want             uint16
	}{
		{"TLS1.2", tls.VersionTLS12},
		{"TLS1.3", tls.VersionTLS13},
	} {
		t.Run(tst.minVersionString, func(t *testing.T) {
			cfg, err := e.CreateServerTLSConfig("../contrib/tls/redis.crt", "../contrib/tls/redis.key", "../contrib/tls/ca.crt", tst.minVersionString)
			if err != nil {
				t.Fatalf("CreateServerTLSConfig() err: %s", err)
			}
			if cfg.GetConfigForClient == nil {
				t.Fatalf("expected GetConfigForClient to be set when a client CA is configured")
			}
			clientConfig, err := cfg.GetConfigForClient(&tls.ClientHelloInfo{})
			if err != nil {
				t.Fatalf("GetConfigForClient() err: %s", err)
			}
			if clientConfig.MinVersion != tst.want {
				t.Errorf("GetConfigForClient() MinVersion = %#x, want %#x", clientConfig.MinVersion, tst.want)
			}
			if clientConfig.ClientAuth != tls.RequireAndVerifyClientCert {
				t.Errorf("GetConfigForClient() ClientAuth = %v, want RequireAndVerifyClientCert", clientConfig.ClientAuth)
			}
		})
	}
}

func TestGetServerCertificateFunc(t *testing.T) {
	// positive test
	_, err := GetServerCertificateFunc("../contrib/tls/ca.crt", "../contrib/tls/ca.key")(nil)
	if err != nil {
		t.Errorf("GetServerCertificateFunc() err: %s", err)
	}

	// negative test
	_, err = GetServerCertificateFunc("/nonexisting/file", "/nonexisting/file")(nil)
	if err == nil {
		t.Errorf("Expected GetServerCertificateFunc() to fail")
	}
}

func TestGetConfigForClientFunc(t *testing.T) {
	// positive test
	_, err := GetConfigForClientFunc("../contrib/tls/redis.crt", "../contrib/tls/redis.key", "../contrib/tls/ca.crt")(nil)
	if err != nil {
		t.Errorf("GetConfigForClientFunc() err: %s", err)
	}

	// negative test
	_, err = GetConfigForClientFunc("/nonexisting/file", "/nonexisting/file", "/nonexisting/file")(nil)
	if err == nil {
		t.Errorf("Expected GetConfigForClientFunc() to fail")
	}
}

func TestLoadCAFileWithoutCertificates(t *testing.T) {
	caFile := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(caFile, []byte("not a certificate\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := LoadCAFile(caFile); err == nil || !strings.Contains(err.Error(), "no PEM certificates found") {
		t.Fatalf("LoadCAFile() err = %v, want a no PEM certificates error", err)
	}

	e, err := NewRedisExporter("", Options{CaCertFile: caFile})
	if err != nil {
		t.Fatalf("NewRedisExporter() err: %s", err)
	}
	if _, err := e.CreateClientTLSConfig(); err == nil {
		t.Fatalf("CreateClientTLSConfig() succeeded with a CA file that has no certificates")
	}
}
