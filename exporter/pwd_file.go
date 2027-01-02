package exporter

import (
	"encoding/json"
	"os"

	"github.com/oliver006/redis_exporter/internal/log"
)

// LoadPwdFile reads the redis password file and returns the password map
func LoadPwdFile(path string) (map[string]string, error) {
	res := make(map[string]string)

	log.Debugf("start load password file: %s", path)
	bytes, err := os.ReadFile(path)
	if err != nil {
		log.Warnf("load password file failed: %s", err)
		return nil, err
	}
	err = json.Unmarshal(bytes, &res)
	if err != nil {
		log.Warnf("password file format error: %s", err)
		return nil, err
	}

	log.Infof("Loaded %d entries from %s", len(res), path)
	for k := range res {
		log.Debugf("%s", log.Address(k))
	}

	return res, nil
}
