package exporter

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const samplePwdFile = "../contrib/sample-pwd-file.json"

func TestLoadPwdFile(t *testing.T) {
	for _, tt := range []struct {
		file    string
		wantErr bool
	}{
		{samplePwdFile, false},
		{"non-existent.json", true},
		{samplePwdFile + "-malformed", true},
	} {
		if _, err := LoadPwdFile(tt.file); (err != nil) != tt.wantErr {
			t.Errorf("LoadPwdFile(%q) error = %v, wantErr %t", tt.file, err, tt.wantErr)
		}
	}
}

func TestPasswordMap(t *testing.T) {
	passwords, err := LoadPwdFile(samplePwdFile)
	if err != nil {
		t.Fatal(err)
	}

	e := newTestExporter(t, "", Options{Namespace: "test", PasswordMap: passwords})
	if pwd, ok := e.lookupPasswordInPasswordMap("redis://localhost:16380"); !ok || pwd != "redis-password" {
		t.Error("expected the password from the sample file")
	}
	if _, ok := e.lookupPasswordInPasswordMap("redis://missing:6379"); ok {
		t.Error("found a password for a missing host")
	}
}

func TestHTTPScrapeWithPasswordFile(t *testing.T) {
	for _, tt := range []struct {
		name          string
		env           string
		wrongPassword bool
		want          []string
	}{
		{"password", "TEST_PWD_REDIS_URI", false, []string{"uptime_in_seconds", "test_up 1"}},
		{"username", "TEST_USER_PWD_REDIS_URI", false, []string{"uptime_in_seconds", "test_up 1"}},
		{"wrong password", "TEST_PWD_REDIS_URI", true, []string{"WRONGPASS", "test_up 0"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			u, err := url.Parse(requireTestURI(t, tt.env))
			if err != nil {
				t.Fatal(err)
			}
			// Keep the username, but force the scrape to get the password from the file.
			username := u.User.Username()
			u.User = nil
			if username != "" {
				u.User = url.User(username)
			}
			target := u.String()
			passwords, err := LoadPwdFile(samplePwdFile)
			if err != nil {
				t.Fatal(err)
			}
			if tt.wrongPassword {
				passwords[target] = "wrong-password"
			}

			e := newTestExporter(t, "", Options{Namespace: "test", PasswordMap: passwords})
			ts := httptest.NewServer(e)
			defer ts.Close()
			body := downloadURL(t, ts.URL+"/scrape?target="+url.QueryEscape(target), http.StatusOK)
			for _, want := range tt.want {
				if !strings.Contains(body, want) {
					t.Errorf("missing %q in scrape response:\n%s", want, body)
				}
			}
		})
	}
}
