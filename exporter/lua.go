package exporter

import (
	"maps"
	"slices"
	"strconv"

	"github.com/gomodule/redigo/redis"
	"github.com/oliver006/redis_exporter/internal/log"
	"github.com/prometheus/client_golang/prometheus"
)

func (e *Exporter) extractLuaScriptMetrics(ch chan<- prometheus.Metric, c redis.Conn, filename string, script []byte) error {
	luaCMD := "EVAL"
	if e.options.LuaScriptReadOnly {
		luaCMD = "EVAL_RO"
	}

	log.Debugf("Evaluating e.options.LuaScript: %s, cmd: %s", filename, luaCMD)
	kv, err := redis.StringMap(doRedisCmd(c, luaCMD, script, 0, 0))
	if err != nil {
		log.Errorf("LuaScript error: %v", err)
		e.registerConstMetricGauge(ch, "script_result", 0, filename)
		return err
	}

	if len(kv) == 0 {
		log.Debugf("Lua script returned no results")
		e.registerConstMetricGauge(ch, "script_result", 2, filename)
		return nil
	}

	// export every valid value even if one can't be parsed, in a stable order so the reported error doesn't change between scrapes
	var parseErr error
	for _, key := range slices.Sorted(maps.Keys(kv)) {
		val, err := strconv.ParseFloat(kv[key], 64)
		if err != nil {
			log.Errorf("Error parsing lua script result for key %s, err: %s", key, err)
			if parseErr == nil {
				parseErr = err
			}
			continue
		}
		e.registerConstMetricGauge(ch, "script_values", val, key, filename)
	}
	if parseErr != nil {
		e.registerConstMetricGauge(ch, "script_result", 0, filename)
		return parseErr
	}
	e.registerConstMetricGauge(ch, "script_result", 1, filename)
	return nil
}
