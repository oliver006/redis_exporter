package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oliver006/redis_exporter/internal/log"
)

func TestGetEnv(t *testing.T) {
	tests := []struct {
		name       string
		key        string
		defaultVal string
		envValue   string
		setEnv     bool
		expected   string
	}{
		{
			name:       "environment variable exists",
			key:        "TEST_ENV_VAR",
			defaultVal: "default",
			envValue:   "from_env",
			setEnv:     true,
			expected:   "from_env",
		},
		{
			name:       "environment variable does not exist",
			key:        "NONEXISTENT_ENV_VAR",
			defaultVal: "default_value",
			setEnv:     false,
			expected:   "default_value",
		},
		{
			name:       "empty environment variable",
			key:        "EMPTY_ENV_VAR",
			defaultVal: "default",
			envValue:   "",
			setEnv:     true,
			expected:   "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.setEnv {
				os.Setenv(tt.key, tt.envValue)
				defer os.Unsetenv(tt.key)
			}

			result := getEnv(tt.key, tt.defaultVal)
			if result != tt.expected {
				t.Errorf("getEnv() = %v, expected %v", result, tt.expected)
			}
		})
	}
}

func TestGetEnvBool(t *testing.T) {
	tests := []struct {
		name       string
		key        string
		defaultVal bool
		envValue   string
		setEnv     bool
		expected   bool
	}{
		{
			name:       "true from environment",
			key:        "TEST_BOOL_TRUE",
			defaultVal: false,
			envValue:   "true",
			setEnv:     true,
			expected:   true,
		},
		{
			name:       "false from environment",
			key:        "TEST_BOOL_FALSE",
			defaultVal: true,
			envValue:   "false",
			setEnv:     true,
			expected:   false,
		},
		{
			name:       "1 from environment (true)",
			key:        "TEST_BOOL_ONE",
			defaultVal: false,
			envValue:   "1",
			setEnv:     true,
			expected:   true,
		},
		{
			name:       "0 from environment (false)",
			key:        "TEST_BOOL_ZERO",
			defaultVal: true,
			envValue:   "0",
			setEnv:     true,
			expected:   false,
		},
		{
			name:       "invalid bool value returns default",
			key:        "TEST_BOOL_INVALID",
			defaultVal: true,
			envValue:   "invalid",
			setEnv:     true,
			expected:   true,
		},
		{
			name:       "environment variable does not exist",
			key:        "NONEXISTENT_BOOL_VAR",
			defaultVal: false,
			setEnv:     false,
			expected:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.setEnv {
				os.Setenv(tt.key, tt.envValue)
				defer os.Unsetenv(tt.key)
			}

			result := getEnvBool(tt.key, tt.defaultVal)
			if result != tt.expected {
				t.Errorf("getEnvBool() = %v, expected %v", result, tt.expected)
			}
		})
	}
}

func TestGetEnvInt64(t *testing.T) {
	tests := []struct {
		name       string
		key        string
		defaultVal int64
		envValue   string
		setEnv     bool
		expected   int64
	}{
		{
			name:       "valid positive integer",
			key:        "TEST_INT_POSITIVE",
			defaultVal: 100,
			envValue:   "1234",
			setEnv:     true,
			expected:   1234,
		},
		{
			name:       "valid negative integer",
			key:        "TEST_INT_NEGATIVE",
			defaultVal: 100,
			envValue:   "-567",
			setEnv:     true,
			expected:   -567,
		},
		{
			name:       "zero value",
			key:        "TEST_INT_ZERO",
			defaultVal: 100,
			envValue:   "0",
			setEnv:     true,
			expected:   0,
		},
		{
			name:       "invalid integer returns default",
			key:        "TEST_INT_INVALID",
			defaultVal: 999,
			envValue:   "not_a_number",
			setEnv:     true,
			expected:   999,
		},
		{
			name:       "empty value returns default",
			key:        "TEST_INT_EMPTY",
			defaultVal: 500,
			envValue:   "",
			setEnv:     true,
			expected:   500,
		},
		{
			name:       "environment variable does not exist",
			key:        "NONEXISTENT_INT_VAR",
			defaultVal: 42,
			setEnv:     false,
			expected:   42,
		},
		{
			name:       "large integer value",
			key:        "TEST_INT_LARGE",
			defaultVal: 1,
			envValue:   "9223372036854775807", // max int64
			setEnv:     true,
			expected:   9223372036854775807,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.setEnv {
				os.Setenv(tt.key, tt.envValue)
				defer os.Unsetenv(tt.key)
			}

			result := getEnvInt64(tt.key, tt.defaultVal)
			if result != tt.expected {
				t.Errorf("getEnvInt64() = %v, expected %v", result, tt.expected)
			}
		})
	}
}

func TestValidateTLSClientConfig(t *testing.T) {
	tests := []struct {
		name        string
		certFile    string
		keyFile     string
		expectError bool
	}{
		{"both files provided", "/path/to/cert.pem", "/path/to/key.pem", false},
		{"both files empty", "", "", false},
		{"only cert file provided", "/path/to/cert.pem", "", true},
		{"only key file provided", "", "/path/to/key.pem", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateTLSClientConfig(tt.certFile, tt.keyFile)
			if tt.expectError {
				if err == nil {
					t.Errorf("validateTLSClientConfig(%s, %s) expected error but got none", tt.certFile, tt.keyFile)
				}
			} else {
				if err != nil {
					t.Errorf("validateTLSClientConfig(%s, %s) unexpected error: %v", tt.certFile, tt.keyFile, err)
				}
			}
		})
	}
}

func TestLoadScripts(t *testing.T) {
	// Create temporary directory for test scripts
	tmpDir := t.TempDir()

	// Create test script files
	script1 := filepath.Join(tmpDir, "script1.lua")
	script1Content := "return {\"key1\", \"value1\"}"
	if err := os.WriteFile(script1, []byte(script1Content), 0644); err != nil {
		t.Fatalf("Failed to create test script1: %v", err)
	}

	script2 := filepath.Join(tmpDir, "script2.lua")
	script2Content := "return {\"key2\", \"value2\"}"
	if err := os.WriteFile(script2, []byte(script2Content), 0644); err != nil {
		t.Fatalf("Failed to create test script2: %v", err)
	}

	tests := []struct {
		name        string
		scriptPath  string
		expectError bool
		expectedLen int
	}{
		{"empty script path", "", false, 0},
		{"single script", script1, false, 1},
		{"multiple scripts", script1 + "," + script2, false, 2},
		{"nonexistent script", "/nonexistent/script.lua", true, 0},
		{"mixed valid and invalid", script1 + ",/nonexistent/script.lua", true, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := loadScripts(tt.scriptPath)
			if tt.expectError {
				if err == nil {
					t.Errorf("loadScripts(%s) expected error but got none", tt.scriptPath)
				}
			} else {
				if err != nil {
					t.Errorf("loadScripts(%s) unexpected error: %v", tt.scriptPath, err)
				}
				if tt.expectedLen == 0 && result != nil {
					t.Errorf("loadScripts(%s) expected nil result but got %v", tt.scriptPath, result)
				}
				if tt.expectedLen > 0 {
					if result == nil {
						t.Errorf("loadScripts(%s) expected non-nil result", tt.scriptPath)
					} else if len(result) != tt.expectedLen {
						t.Errorf("loadScripts(%s) expected %d scripts, got %d", tt.scriptPath, tt.expectedLen, len(result))
					}
				}
			}

			// Verify content for successful cases
			if !tt.expectError && tt.expectedLen > 0 {
				scripts := strings.SplitSeq(tt.scriptPath, ",")
				for scriptPath := range scripts {
					if content, exists := result[scriptPath]; !exists {
						t.Errorf("loadScripts(%s) missing script %s", tt.scriptPath, scriptPath)
					} else if len(content) == 0 {
						t.Errorf("loadScripts(%s) empty content for script %s", tt.scriptPath, scriptPath)
					}
				}
			}
		})
	}
}

func TestSetupLogging(t *testing.T) {
	tests := []struct {
		name          string
		isDebug       bool
		level, format string
		want          []string
	}{
		{"debug overrides error", true, "error", "txt", []string{"debug", "info", "debug", "info", "warning", "error"}},
		{"debug level", false, "debug", "txt", []string{"info", "debug", "info", "warning", "error"}},
		{"info level", false, "info", "txt", []string{"info", "info", "warning", "error"}},
		{"warn level", false, "warn", "txt", []string{"warning", "error"}},
		{"warning alias", false, "WARNING", "json", []string{"warning", "error"}},
		{"error level", false, "error", "json", []string{"error"}},
		{"invalid level defaults to info", false, "invalid", "txt", []string{"info", "info", "warning", "error"}},
		{"unknown format defaults to text", false, "warn", "other", []string{"warning", "error"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			t.Cleanup(setupLogging(&buf, tt.isDebug, tt.level, tt.format))
			log.Debugf("debug")
			log.Infof("info")
			log.Warnf("warning")
			log.Errorf("error")

			lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
			if len(lines) != len(tt.want) {
				t.Fatalf("want %d lines, got %q", len(tt.want), lines)
			}
			for i, level := range tt.want {
				if tt.format == "json" {
					var entry struct{ Level string }
					if err := json.Unmarshal([]byte(lines[i]), &entry); err != nil || entry.Level != level {
						t.Errorf("want JSON level %q, got %q", level, lines[i])
					}
				} else if !strings.Contains(lines[i], " level="+level+" ") {
					t.Errorf("want text level %q, got %q", level, lines[i])
				}
			}
		})
	}
}

// Run the flag parser and fatal exit paths in a separate process.
func TestLoggingCLI(t *testing.T) {
	if flag.Arg(0) == "redis_exporter" {
		os.Args = flag.Args()
		main()
		os.Exit(0)
	}

	run := func(t *testing.T, args ...string) (string, string, int) {
		t.Helper()
		// Bound the subprocess in case invalid configuration starts the server.
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestLoggingCLI$", "--", "redis_exporter"}, args...)...)
		cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "REDIS_") })
		cmd.Env = append(cmd.Env, "REDIS_EXPORTER_LOG_FORMAT=json", "REDIS_EXPORTER_LOG_LEVEL=error", "REDIS_EXPORTER_DEBUG=true")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
			t.Fatal(err)
		}
		return stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()
	}

	const banner = ` level=info msg="Redis Metrics Exporter `
	stdout, stderr, code := run(t, "--version")
	if code != 0 || stderr != "" || !strings.Contains(stdout, banner) || strings.Count(stdout, "\n") != 1 {
		t.Fatalf("--version returned %d, stdout %q, stderr %q", code, stdout, stderr)
	}

	stdout, stderr, code = run(t, "--connection-timeout=invalid")
	lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
	if code != 1 || stdout != "" || len(lines) != 4 || !strings.Contains(lines[0], banner) ||
		!strings.HasPrefix(lines[1], `{"level":"debug","msg":"Enabling debug output",`) ||
		!strings.HasPrefix(lines[2], `{"level":"info","msg":"Setting log level to \"debug\"",`) ||
		!strings.HasPrefix(lines[3], `{"level":"fatal","msg":"Couldn't parse connection timeout duration,`) {
		t.Fatalf("invalid timeout returned %d, stdout %q, stderr %q", code, stdout, stderr)
	}

	missing := filepath.Join(t.TempDir(), "missing.pem")
	for _, tt := range []struct {
		name string
		args []string
		want string
	}{
		{"key groups", []string{"--max-distinct-key-groups=-1"}, "max-distinct-key-groups must not be negative"},
		{"conflicting auth flags", []string{"--basic-auth-password=a", "--basic-auth-hash-password=b"}, "cannot set both basic auth password and basic auth hash password"},
		{"incomplete client TLS pair", []string{"--tls-client-cert-file=" + missing}, "TLS client key file and cert file should both be present"},
		{"missing client CA", []string{"--tls-ca-cert-file=" + missing}, missing},
		{"missing server certificate", []string{"--tls-server-cert-file=" + missing, "--tls-server-key-file=" + missing}, missing},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stdout, stderr, code := run(t, append([]string{"--debug=false"}, tt.args...)...)
			lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
			if code != 1 || stdout != "" || len(lines) != 2 || !strings.Contains(lines[0], banner) {
				t.Fatalf("startup returned %d, stdout %q, stderr %q", code, stdout, stderr)
			}
			var entry struct{ Level, Msg string }
			if err := json.Unmarshal([]byte(lines[1]), &entry); err != nil || entry.Level != "fatal" || !strings.Contains(entry.Msg, tt.want) {
				t.Errorf("expected fatal log containing %q, got %q", tt.want, lines[1])
			}
		})
	}
}

func TestCreatePrometheusRegistry(t *testing.T) {
	tests := []struct {
		name                 string
		redisMetricsOnly     bool
		inclGoRuntimeMetrics bool
		description          string
	}{
		{"redis metrics only", true, false, "should create registry with only Redis metrics"},
		{"redis + process metrics", false, false, "should create registry with Redis and process metrics"},
		{"all metrics", false, true, "should create registry with process and Go metrics"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			registry := createPrometheusRegistry(tt.redisMetricsOnly, tt.inclGoRuntimeMetrics)
			if registry == nil {
				t.Errorf("createPrometheusRegistry(%v, %v) returned nil registry", tt.redisMetricsOnly, tt.inclGoRuntimeMetrics)
			}

			// Verify it's a valid Prometheus registry (it's already *prometheus.Registry)

			// Basic functionality test - gather metrics
			metricFamilies, err := registry.Gather()
			if err != nil {
				t.Errorf("createPrometheusRegistry(%v, %v) registry.Gather() error: %v", tt.redisMetricsOnly, tt.inclGoRuntimeMetrics, err)
			}

			// When redisMetricsOnly=false, inclGoRuntimeMetrics=false we should have process metrics
			// When redisMetricsOnly=false, inclGoRuntimeMetrics=true we should have Go process+runtime metrics
			// When redisMetricsOnly=true, we should have fewer (or no) built-in metrics
			if !tt.redisMetricsOnly {
				if len(metricFamilies) == 0 {
					t.Errorf("createPrometheusRegistry(%v, %v) expected Go process+runtime metrics but got none", tt.redisMetricsOnly, tt.inclGoRuntimeMetrics)
				}
				if !tt.inclGoRuntimeMetrics {
					if len(metricFamilies) > 20 { // process metrics count is less than 10
						t.Errorf("createPrometheusRegistry(%v, %v) expected only process metrics but got %v metrics", tt.redisMetricsOnly, tt.inclGoRuntimeMetrics, len(metricFamilies))
					}
				}
			}
		})
	}
}

// Integration test to verify the functions work together
func TestMainFunctionsIntegration(t *testing.T) {
	// Test that the extracted functions can be used together
	tmpDir := t.TempDir()
	scriptFile := filepath.Join(tmpDir, "test.lua")
	scriptContent := "return redis.call('ping')"

	if err := os.WriteFile(scriptFile, []byte(scriptContent), 0644); err != nil {
		t.Fatalf("Failed to create test script: %v", err)
	}

	// Test logging setup
	var buf bytes.Buffer
	t.Cleanup(setupLogging(&buf, false, "debug", "json"))
	log.Debugf("test message")
	if !strings.Contains(buf.String(), `"level":"debug","msg":"test message"`) {
		t.Errorf("expected JSON debug log, got %q", buf.String())
	}

	// Test script loading
	scripts, err := loadScripts(scriptFile)
	if err != nil {
		t.Errorf("loadScripts failed: %v", err)
	}

	if len(scripts) != 1 {
		t.Errorf("Expected 1 script, got %d", len(scripts))
	}

	if string(scripts[scriptFile]) != scriptContent {
		t.Errorf("Script content mismatch")
	}

	// Test TLS validation
	if err := validateTLSClientConfig("/cert.pem", ""); err == nil {
		t.Error("Expected TLS validation error for mismatched cert/key")
	}

	if err := validateTLSClientConfig("/cert.pem", "/key.pem"); err != nil {
		t.Errorf("Unexpected TLS validation error: %v", err)
	}

	// Test registry creation
	registry := createPrometheusRegistry(true, false)
	if registry == nil {
		t.Error("Registry creation failed")
	}
}

func TestValidateAuthParams(t *testing.T) {
	tests := []struct {
		name                  string
		basicAuthPassword     string
		basicAuthHashPassword string
		expectError           bool
	}{
		{
			name:                  "Both passwords set",
			basicAuthPassword:     "password",
			basicAuthHashPassword: "$2b$12$ODSJd0tmxY7H/adgD7R5SO43d8nmhUsa8OM6Weo7VFs3MbrsEY7tu",
			expectError:           true,
		},
		{
			name:                  "Only basicAuthPassword set",
			basicAuthPassword:     "password",
			basicAuthHashPassword: "",
			expectError:           false,
		},
		{
			name:                  "Only basicAuthHashPassword set",
			basicAuthPassword:     "",
			basicAuthHashPassword: "$2b$12$ODSJd0tmxY7H/adgD7R5SO43d8nmhUsa8OM6Weo7VFs3MbrsEY7tu",
			expectError:           false,
		},
		{
			name:                  "Invalid basicAuthHashPassword",
			basicAuthPassword:     "",
			basicAuthHashPassword: "invalid_hash",
			expectError:           true,
		},
		{
			name:                  "Neither password set",
			basicAuthPassword:     "",
			basicAuthHashPassword: "",
			expectError:           false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateAuthParams(tt.basicAuthPassword, tt.basicAuthHashPassword)
			if (err != nil) != tt.expectError {
				t.Errorf("Expected error: %v, got: %v", tt.expectError, err)
			}
		})
	}
}
