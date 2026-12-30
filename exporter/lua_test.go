package exporter

import (
	"fmt"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestLuaScript(t *testing.T) {
	for _, tst := range []struct {
		Name              string
		Script            string
		LuaScriptReadOnly bool
		ExpectedKeys      int
		ExpectedError     bool
		Wants             []string
	}{
		{
			Name:         "ok1",
			Script:       `return {"a", "11", "b", "12", "c", "13"}`,
			ExpectedKeys: 4,
			Wants:        []string{`test_exporter_last_scrape_error{err=""} 0`, `test_script_values{filename="test.lua",key="a"} 11`, `test_script_values{filename="test.lua",key="b"} 12`, `test_script_values{filename="test.lua",key="c"} 13`, `test_script_result{filename="test.lua"} 1`},
		},
		{
			Name:         "ok2",
			Script:       `return {"key1", "6389"}`,
			ExpectedKeys: 4,
			Wants:        []string{`test_exporter_last_scrape_error{err=""} 0`, `test_script_values{filename="test.lua",key="key1"} 6389`, `test_script_result{filename="test.lua"} 1`},
		},
		{
			Name:         "ok3",
			Script:       `return {} `,
			ExpectedKeys: 1,
			Wants:        []string{`test_script_result{filename="test.lua"} 2`},
		},
		{
			Name:          "borked1",
			Script:        `return {"key1"   BROKEN `,
			ExpectedKeys:  1,
			ExpectedError: true,
			Wants:         []string{`test_exporter_last_scrape_error`, `err="ERR Error compiling script`, `test_script_result{filename="test.lua"} 0`},
		},
		{
			Name:          "borked2",
			Script:        `return {"key1", "abc"}`,
			ExpectedKeys:  1,
			ExpectedError: true,
			Wants:         []string{`test_exporter_last_scrape_error{err="strconv.ParseFloat: parsing \"abc\": invalid syntax"} 1`, `test_script_result{filename="test.lua"} 0`},
		},
		{
			Name:              "borked3",
			Script:            `redis.call('SET', 'foo', 'bar'); return {"key1", "123"}`,
			LuaScriptReadOnly: true,
			ExpectedKeys:      1,
			ExpectedError:     true,
			Wants:             []string{`test_exporter_last_scrape_error`, `err="ERR Write commands are not allowed from read-only scripts.`, `test_script_result{filename="test.lua"} 0`},
		},
	} {
		t.Run(tst.Name, func(t *testing.T) {
			e, _ := NewRedisExporter(
				os.Getenv("TEST_REDIS_URI"),
				Options{
					Namespace:         "test",
					LuaScript:         map[string][]byte{"test.lua": []byte(tst.Script)},
					LuaScriptReadOnly: tst.LuaScriptReadOnly,
				})
			ts := httptest.NewServer(e)
			defer ts.Close()

			body := downloadURL(t, ts.URL+"/metrics")

			for _, want := range tst.Wants {
				if !strings.Contains(body, want) {
					t.Errorf(`error, expected string "%s" in body, got body: \n\n%s`, want, body)
				}
			}
		})
	}
}

func TestLuaScriptErrorDoesNotSkipOtherScripts(t *testing.T) {
	addr := startClusterDatabaseServer(t, func(args []string, _ *int, _ *bool, _ string) string {
		switch {
		case args[0] == "INFO":
			return "$15\r\n# Server\r\nx:1\r\n\r\n"
		case args[0] == "EVAL" && args[1] == "bad":
			return "-ERR Error compiling script\r\n"
		case args[0] == "EVAL":
			return "*2\r\n$1\r\nk\r\n$1\r\n1\r\n"
		}
		return "-ERR unknown command\r\n"
	})

	e, err := NewRedisExporter("redis://"+addr, Options{
		Namespace:         "test",
		ConfigCommandName: "-",
		LuaScript: map[string][]byte{
			"a.lua": []byte("bad"),
			"b.lua": []byte("good"),
			"c.lua": []byte("good"),
			"d.lua": []byte("good"),
			"e.lua": []byte("good"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(e)
	defer ts.Close()

	// map iteration order is random, so scrape a few times
	for i := range 10 {
		body := downloadURL(t, ts.URL+"/metrics")
		for _, want := range []string{
			`test_exporter_last_scrape_error{err="ERR Error compiling script"} 1`,
			`test_script_result{filename="a.lua"} 0`,
			`test_script_result{filename="b.lua"} 1`,
			`test_script_result{filename="c.lua"} 1`,
			`test_script_result{filename="d.lua"} 1`,
			`test_script_result{filename="e.lua"} 1`,
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("scrape %d: expected %q in body", i, want)
			}
		}
	}
}

func TestLuaScriptUsesDatabaseFromAddress(t *testing.T) {
	for _, tst := range []struct {
		name, path, want string
	}{
		{"default database", "", `test_script_values{filename="test.lua",key="db"} 0`},
		{"database in address", "/2", `test_script_values{filename="test.lua",key="db"} 2`},
	} {
		t.Run(tst.name, func(t *testing.T) {
			addr := startClusterDatabaseServer(t, func(args []string, db *int, _ *bool, _ string) string {
				switch args[0] {
				case "INFO":
					return "$15\r\n# Server\r\nx:1\r\n\r\n"
				case "SELECT":
					*db, _ = strconv.Atoi(args[1])
					return "+OK\r\n"
				case "EVAL":
					return fmt.Sprintf("*2\r\n$2\r\ndb\r\n$1\r\n%d\r\n", *db)
				}
				return "-ERR unknown command\r\n"
			})

			e, err := NewRedisExporter("redis://"+addr+tst.path, Options{
				Namespace:         "test",
				ConfigCommandName: "-",
				CheckSingleKeys:   "db1=queue",
				LuaScript:         map[string][]byte{"test.lua": []byte("script")},
			})
			if err != nil {
				t.Fatal(err)
			}
			ts := httptest.NewServer(e)
			defer ts.Close()

			body := downloadURL(t, ts.URL+"/metrics")
			for _, want := range []string{tst.want, `test_script_result{filename="test.lua"} 1`} {
				if !strings.Contains(body, want+"\n") {
					t.Errorf("expected %q in body, got:\n%s", want, body)
				}
			}
		})
	}
}

func TestLuaScriptConnectionError(t *testing.T) {
	var selects atomic.Int32
	addr := startClusterDatabaseServer(t, func(args []string, _ *int, _ *bool, _ string) string {
		switch args[0] {
		case "INFO":
			return "$15\r\n# Server\r\nx:1\r\n\r\n"
		case "SELECT":
			// only the first connection of the scrape succeeds
			if selects.Add(1) > 1 {
				return "-ERR max number of clients reached\r\n"
			}
			return "+OK\r\n"
		}
		return "-ERR unknown command\r\n"
	})

	e, err := NewRedisExporter("redis://"+addr+"/2", Options{
		Namespace:         "test",
		ConfigCommandName: "-",
		LuaScript:         map[string][]byte{"a.lua": []byte("a"), "b.lua": []byte("b")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(e)
	defer ts.Close()

	body := downloadURL(t, ts.URL+"/metrics")
	for _, want := range []string{
		`test_exporter_last_scrape_error{err="ERR max number of clients reached"} 1`,
		`test_script_result{filename="a.lua"} 0`,
		`test_script_result{filename="b.lua"} 0`,
	} {
		if !strings.Contains(body, want+"\n") {
			t.Errorf("expected %q in body, got:\n%s", want, body)
		}
	}
}
