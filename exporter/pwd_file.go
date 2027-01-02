package exporter

import (
	"encoding/json"
	"os"

	"github.com/oliver006/redis_exporter/internal/log"
)

// LoadPwdFile reads the redis password file and returns the password map
func LoadPwdFile(passwordFile string) (map[string]string, error) {
	res := make(map[string]string)

	log.Debugf("start load password file: %s", passwordFile)
	bytes, err := os.ReadFile(passwordFile)
	if err != nil {
		log.Warnf("load password file failed: %s", err)
		return nil, err
	}
	err = json.Unmarshal(bytes, &res)
	if err != nil {
		log.Warnf("password file format error: %s", err)
		return nil, err
	}

	log.Infof("Loaded %d entries from %s", len(res), passwordFile)
	for k := range res {
		log.Debugf("%s", log.Address(k))
	}

	return res, nil
}
