package exporter

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/gomodule/redigo/redis"
	"github.com/mna/redisc"
	log "github.com/sirupsen/logrus"
)

func (e *Exporter) configureOptions(uri string) ([]redis.DialOption, error) {
	tlsConfig, err := e.CreateClientTLSConfig()
	if err != nil {
		return nil, err
	}

	options := []redis.DialOption{
		redis.DialConnectTimeout(e.options.ConnectionTimeouts),
		redis.DialReadTimeout(e.options.ConnectionTimeouts),
		redis.DialWriteTimeout(e.options.ConnectionTimeouts),
		redis.DialTLSConfig(tlsConfig),
		redis.DialUseTLS(strings.HasPrefix(e.redisAddr, "rediss://")),
	}

	if e.options.User != "" {
		options = append(options, redis.DialUsername(e.options.User))
	}

	if e.options.Password != "" {
		options = append(options, redis.DialPassword(e.options.Password))
	}

	if pwd, ok := e.lookupPasswordInPasswordMap(uri); ok && pwd != "" {
		options = append(options, redis.DialPassword(pwd))
	}

	return options, nil
}

func (e *Exporter) lookupPasswordInPasswordMap(uri string) (string, bool) {
	u, err := url.Parse(uri)
	if err != nil {
		return "", false
	}

	if e.options.User != "" {
		u.User = url.User(e.options.User)
	}
	uri = u.String()

	// strip solo ":" if present in uri that has a username (and no pwd)
	uri = strings.Replace(uri, fmt.Sprintf(":@%s", u.Host), fmt.Sprintf("@%s", u.Host), 1)

	log.Debugf("looking up in pwd map, uri: %s", uri)
	if pwd, ok := e.options.PasswordMap[uri]; ok && pwd != "" {
		return pwd, true
	}
	return "", false
}

func (e *Exporter) connectToRedis() (redis.Conn, error) {
	uri := e.redisAddr
	if !strings.Contains(uri, "://") {
		uri = "redis://" + uri
	}

	options, err := e.configureOptions(uri)
	if err != nil {
		return nil, err
	}

	frags := strings.SplitN(uri, "://", 2)
	switch strings.ToLower(frags[0]) {
	case "redis", "rediss", "valkey", "valkeys":
		// Preserve URL credentials, database selection and the original error.
		log.Debugf("Trying DialURL(): %s", uri)
		c, err := redis.DialURL(uri, options...)
		return c, redactURLError(err)
	default:
		log.Debugf("Trying Dial(): %s %s", frags[0], frags[1])
		return redis.Dial(frags[0], frags[1], options...)
	}
}

// redactURLError replaces the *url.Error that redis.DialURL returns for an
// address that can't be parsed. Its text contains the whole address, password
// included, and the connection error is exposed as the err label of
// exporter_last_scrape_error. The wrapped reason can quote part of the input too
// (invalid URL escape "%1", invalid port ":abc" after host), so only the kind
// of failure is kept. The full error is still logged at debug level.
func redactURLError(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}

	var escapeErr url.EscapeError
	var hostErr url.InvalidHostError
	switch {
	case errors.As(urlErr.Err, &escapeErr):
		return errors.New("invalid redis address: invalid URL escape")
	case errors.As(urlErr.Err, &hostErr):
		return errors.New("invalid redis address: invalid character in host name")
	case strings.HasPrefix(urlErr.Err.Error(), "invalid port"):
		return errors.New("invalid redis address: invalid port")
	}
	return errors.New("invalid redis address: malformed URL")
}

func (e *Exporter) connectToRedisCluster() (redis.Conn, error) {
	return e.connectToRedisClusterDatabase(0)
}

func (e *Exporter) connectToRedisClusterDatabase(db int) (redis.Conn, error) {
	uri := e.redisAddr
	if !strings.Contains(uri, "://") {
		uri = "redis://" + uri
	}

	options, err := e.configureOptions(uri)
	if err != nil {
		return nil, err
	}
	if db > 0 {
		// Applied to every connection, including replacements after MOVED/ASK.
		options = append(options, redis.DialDatabase(db))
	}

	// remove url scheme for redis.Cluster.StartupNodes
	if strings.Contains(uri, "://") {
		u, err := url.Parse(uri)
		if err != nil {
			return nil, redactURLError(err)
		}
		// redisc is given host:port only, so apply the URL credentials here.
		if u.User != nil {
			username := u.User.Username()
			if password, ok := u.User.Password(); password != "" {
				if username != "" {
					options = append(options, redis.DialUsername(username))
				}
				options = append(options, redis.DialPassword(password))
			} else if !ok && username != "" {
				// "password@" form: prepended so that --redis.password and the password file win
				options = append([]redis.DialOption{redis.DialPassword(username)}, options...)
			}
		}
		if u.Port() == "" {
			uri = u.Host + ":6379"
		} else {
			uri = u.Host
		}
	} else {
		if frags := strings.Split(uri, ":"); len(frags) != 2 {
			uri = uri + ":6379"
		}
	}

	log.Debugf("Creating cluster object")
	cluster := redisc.Cluster{
		StartupNodes: []string{uri},
		DialOptions:  options,
		// redisc v1.4.0 passes unbracketed IPv6 endpoints from CLUSTER SLOTS
		// and MOVED/ASK. Normalize before redis.Dial, including TLS host parsing.
		// Remove this hook once we pick up mna/redisc#53 and #54.
		CreatePool: func(addr string, opts ...redis.DialOption) (*redis.Pool, error) {
			if i := strings.LastIndexByte(addr, ':'); i > 0 && net.ParseIP(addr[:i]) != nil {
				addr = net.JoinHostPort(addr[:i], addr[i+1:])
			}
			// MaxIdle defaults to zero, so Close still closes the socket.
			return &redis.Pool{Dial: func() (redis.Conn, error) {
				return redis.Dial("tcp", addr, opts...)
			}}, nil
		},
	}
	log.Debugf("Running refresh on cluster object")
	if err := cluster.Refresh(); err != nil {
		log.Errorf("Cluster refresh failed: %v", err)
		return nil, fmt.Errorf("cluster refresh failed: %w", err)
	}

	log.Debugf("Creating redis connection object")
	// Dial bypasses CreatePool, including on redirects.
	c, err := redisc.RetryConn(cluster.Get(), 10, 100*time.Millisecond)
	if err != nil {
		log.Errorf("RetryConn failed: %v", err)
		return nil, fmt.Errorf("retryConn failed: %w", err)
	}

	return c, err
}

func doRedisCmd(c redis.Conn, cmd string, args ...any) (any, error) {
	log.Debugf("c.Do() - running command: %s args: [%v]", cmd, args)
	res, err := c.Do(cmd, args...)
	if err != nil {
		log.Debugf("c.Do() - err: %s", err)
	}
	log.Debugf("c.Do() - done")
	return res, err
}
