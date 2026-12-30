package exporter

import (
	"strings"
	"testing"
)

func TestLuaScript(t *testing.T) {
	addr := requireTestURI(t, "TEST_REDIS_URI")
	for _, tst := range []struct {
		Name              string
		Script            string
		LuaScriptReadOnly bool
		Wants             []string
	}{
		{
			Name:   "ok1",
			Script: `return {"a", "11", "b", "12", "c", "13"}`,
			Wants:  []string{`test_exporter_last_scrape_error{err=""} 0`, `test_script_values{filename="test.lua",key="a"} 11`, `test_script_values{filename="test.lua",key="b"} 12`, `test_script_values{filename="test.lua",key="c"} 13`, `test_script_result{filename="test.lua"} 1`},
		},
		{
			Name:   "ok2",
			Script: `return {"key1", "6389"}`,
			Wants:  []string{`test_exporter_last_scrape_error{err=""} 0`, `test_script_values{filename="test.lua",key="key1"} 6389`, `test_script_result{filename="test.lua"} 1`},
		},
		{
			Name:   "ok3",
			Script: `return {} `,
			Wants:  []string{`test_script_result{filename="test.lua"} 2`},
		},
		{
			Name:   "borked1",
			Script: `return {"key1"   BROKEN `,
			Wants:  []string{`test_exporter_last_scrape_error`, `err="ERR Error compiling script`, `test_script_result{filename="test.lua"} 0`},
		},
		{
			Name:   "borked2",
			Script: `return {"key1", "abc"}`,
			Wants:  []string{`test_exporter_last_scrape_error{err="strconv.ParseFloat: parsing \"abc\": invalid syntax"} 1`, `test_script_result{filename="test.lua"} 0`},
		},
		{
			Name:              "borked3",
			Script:            `redis.call('SET', 'foo', 'bar'); return {"key1", "123"}`,
			LuaScriptReadOnly: true,
			Wants:             []string{`test_exporter_last_scrape_error`, `err="ERR Write commands are not allowed from read-only scripts.`, `test_script_result{filename="test.lua"} 0`},
		},
	} {
		t.Run(tst.Name, func(t *testing.T) {
			e := newTestExporter(t, addr, Options{
				Namespace:         "test",
				LuaScript:         map[string][]byte{"test.lua": []byte(tst.Script)},
				LuaScriptReadOnly: tst.LuaScriptReadOnly,
			})

			body := scrapeMetrics(t, e)

			for _, want := range tst.Wants {
				if !strings.Contains(body, want) {
					t.Errorf(`error, expected string "%s" in body, got body: \n\n%s`, want, body)
				}
			}
		})
	}
}

func TestLuaScriptErrorDoesNotSkipOtherScripts(t *testing.T) {
	addr := requireTestURI(t, "TEST_REDIS_URI")
	e := newTestExporter(t, addr, Options{
		Namespace: "test",
		LuaScript: map[string][]byte{
			"a.lua": []byte(`return redis.error_reply("ERR first script failed")`),
			"b.lua": []byte(`return {"k", "42"}`),
			"c.lua": []byte(`return redis.error_reply("ERR last script failed")`),
		},
	})

	body := scrapeMetrics(t, e)
	for _, want := range []string{
		`test_exporter_last_scrape_error{err="ERR first script failed"} 1`,
		`test_script_result{filename="a.lua"} 0`,
		`test_script_result{filename="b.lua"} 1`,
		`test_script_values{filename="b.lua",key="k"} 42`,
		`test_script_result{filename="c.lua"} 0`,
	} {
		if !strings.Contains(body, want+"\n") {
			t.Errorf("missing %s", want)
		}
	}
}

func TestLuaScriptInvalidValueDoesNotSkipOtherValues(t *testing.T) {
	addr := requireTestURI(t, "TEST_REDIS_URI")
	e := newTestExporter(t, addr, Options{
		Namespace: "test",
		LuaScript: map[string][]byte{
			"test.lua": []byte(`return {"a", "1", "b", "not-a-number", "c", "3", "d", "4", "e", "n/a", "f", "6"}`),
		},
	})

	body := scrapeMetrics(t, e)
	for _, want := range []string{
		`test_exporter_last_scrape_error{err="strconv.ParseFloat: parsing \"not-a-number\": invalid syntax"} 1`,
		`test_script_result{filename="test.lua"} 0`,
		`test_script_values{filename="test.lua",key="a"} 1`,
		`test_script_values{filename="test.lua",key="c"} 3`,
		`test_script_values{filename="test.lua",key="d"} 4`,
		`test_script_values{filename="test.lua",key="f"} 6`,
	} {
		if !strings.Contains(body, want+"\n") {
			t.Errorf("missing %s", want)
		}
	}
}
