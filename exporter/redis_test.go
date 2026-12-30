package exporter

import (
	"errors"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

type redisReply struct {
	value any
	err   error
}

// queuedRedisConn returns the supplied replies in order for Do and Receive.
type queuedRedisConn struct {
	replies []redisReply
	calls   [][]any
}

func (c *queuedRedisConn) Close() error              { return nil }
func (c *queuedRedisConn) Err() error                { return nil }
func (c *queuedRedisConn) Send(string, ...any) error { return nil }
func (c *queuedRedisConn) Flush() error              { return nil }

func (c *queuedRedisConn) Do(commandName string, args ...any) (any, error) {
	c.calls = append(c.calls, append([]any{commandName}, args...))
	return c.Receive()
}

func (c *queuedRedisConn) Receive() (any, error) {
	if len(c.replies) == 0 {
		return nil, errors.New("no Redis reply queued")
	}
	reply := c.replies[0]
	c.replies = c.replies[1:]
	return reply.value, reply.err
}

func TestHostVariations(t *testing.T) {
	host := strings.ReplaceAll(os.Getenv("TEST_REDIS_URI"), "redis://", "")

	for _, prefix := range []string{"", "redis://", "tcp://", "REDIS://"} {
		e, _ := NewRedisExporter(prefix+host, Options{SkipTLSVerification: true})
		c, err := e.connectToRedis()
		if err != nil {
			t.Errorf("connectToRedis() err: %s", err)
			continue
		}

		if _, err := c.Do("PING", ""); err != nil {
			t.Errorf("PING err: %s", err)
		}

		c.Close()
	}
}

func TestValkeyScheme(t *testing.T) {
	host := os.Getenv("TEST_VALKEY9_URI")

	e, _ := NewRedisExporter(host, Options{SkipTLSVerification: true})
	c, err := e.connectToRedis()
	if err != nil {
		t.Fatalf("connectToRedis() err: %s", err)
	}

	if _, err := c.Do("PING", ""); err != nil {
		t.Errorf("PING err: %s", err)
	}

	c.Close()
}

func TestPasswordProtectedInstance(t *testing.T) {
	userAddr := os.Getenv("TEST_USER_PWD_REDIS_URI")
	if userAddr == "" {
		t.Skipf("Skipping TestHTTPScrapeWithPasswordFile, missing env variables")
	}

	parsedPassword := ""
	parsed, err := url.Parse(userAddr)
	if err == nil && parsed.User != nil {
		parsedPassword, _ = parsed.User.Password()
	}

	tsts := []struct {
		name string
		addr string
		user string
		pwd  string
	}{
		{
			name: "TEST_PWD_REDIS_URI",
			addr: os.Getenv("TEST_PWD_REDIS_URI"),
		},
		{
			name: "TEST_USER_PWD_REDIS_URI",
			addr: userAddr,
		},
		{
			name: "parsed-TEST_USER_PWD_REDIS_URI",
			addr: parsed.Host,
			user: parsed.User.Username(),
			pwd:  parsedPassword,
		},
	}

	for _, tst := range tsts {
		t.Run(tst.name, func(t *testing.T) {
			e, _ := NewRedisExporter(
				tst.addr,
				Options{
					Namespace: "test",
					User:      tst.user,
					Password:  tst.pwd,
				})
			ts := httptest.NewServer(e)
			defer ts.Close()

			body := downloadURL(t, ts.URL+"/metrics")
			if !strings.Contains(body, "test_up 1") {
				t.Errorf(`%s - response to /metric doesn't contain "test_up 1"`, tst)
			}
		})
	}
}

func TestPasswordInvalid(t *testing.T) {
	if os.Getenv("TEST_PWD_REDIS_URI") == "" {
		t.Skipf("TEST_PWD_REDIS_URI not set - skipping")
	}

	testPwd := "redis-password"
	uri := strings.Replace(os.Getenv("TEST_PWD_REDIS_URI"), testPwd, "wrong-pwd", -1)

	e, _ := NewRedisExporter(uri, Options{Namespace: "test"})
	ts := httptest.NewServer(e)
	defer ts.Close()

	want := `test_exporter_last_scrape_error{err="WRONGPASS invalid username-password pair or user is disabled."} 1`
	body := downloadURL(t, ts.URL+"/metrics")
	if !strings.Contains(body, want) {
		t.Errorf(`error, expected string "%s" in body, got body: \n\n%s`, want, body)
	}
}

func TestConnectToClusterUsingPasswordFile(t *testing.T) {
	clusterUri := os.Getenv("TEST_VALKEY_CLUSTER_PASSWORD_URI")
	if clusterUri == "" {
		t.Skipf("TEST_VALKEY_CLUSTER_PASSWORD_URI is not set")
	}
	passMap := map[string]string{clusterUri: "redis-password"}
	wrongPassMap := map[string]string{"redis://valkey-cluster-password-wrong:7006": "redis-password"}

	tsts := []struct {
		name         string
		isCluster    bool
		passMap      map[string]string
		refreshError bool
	}{
		{name: "ConnectToCluster using password file with cluster mode", isCluster: true, passMap: passMap, refreshError: false},
		{name: "ConnectToCluster using password file without cluster mode", isCluster: false, passMap: passMap, refreshError: false},
		{name: "ConnectToCluster using password file with cluster mode failed", isCluster: false, passMap: wrongPassMap, refreshError: true},
	}
	for _, tst := range tsts {
		t.Run(tst.name, func(t *testing.T) {
			e, _ := NewRedisExporter(clusterUri, Options{
				SkipTLSVerification: true,
				PasswordMap:         tst.passMap,
				IsCluster:           tst.isCluster,
			})
			_, err := e.connectToRedisCluster()
			t.Logf("connectToRedisCluster() err: %s", err)
			if err != nil && strings.Contains(err.Error(), "Cluster refresh failed:") && !tst.refreshError {
				t.Fatalf("Test Cluster connection Failed error")
			}
			if !tst.refreshError && err != nil {
				t.Fatalf("Test Cluster connection Failed, err: %s", err)
			}
		})
	}
}

func TestConnectToClusterUsingPasswordInURL(t *testing.T) {
	clusterUri := os.Getenv("TEST_VALKEY_CLUSTER_PASSWORD_URI")
	if clusterUri == "" {
		t.Skipf("TEST_VALKEY_CLUSTER_PASSWORD_URI is not set")
	}

	// password file key for the "bob@" case
	bobURI := strings.Replace(clusterUri, "://", "://bob@", 1)

	// the wrong --redis.password and --redis.user check that an explicit URL password takes
	// precedence, the other cases that the configured password is kept without one
	for _, tst := range []struct {
		userInfo string
		opts     Options
	}{
		{userInfo: ":redis-password@", opts: Options{Password: "wrong-password"}},
		{userInfo: "default:redis-password@", opts: Options{User: "wrong-user"}},
		{userInfo: "bob@", opts: Options{Password: "redis-password"}},
		{userInfo: "bob@", opts: Options{PasswordMap: map[string]string{bobURI: "redis-password"}}},
		{userInfo: "default:@", opts: Options{Password: "redis-password"}},
		{userInfo: ":@", opts: Options{Password: "redis-password"}},
		{userInfo: "redis-password@"},
	} {
		t.Run(tst.userInfo, func(t *testing.T) {
			e, _ := NewRedisExporter(strings.Replace(clusterUri, "://", "://"+tst.userInfo, 1), tst.opts)
			c, err := e.connectToRedisCluster()
			if err != nil {
				t.Fatalf("connectToRedisCluster() err: %s", err)
			}
			c.Close()
		})
	}
}
