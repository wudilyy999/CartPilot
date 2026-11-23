package store

import (
	"testing"

	"github.com/Zesadv7/voyacart-agent/pkg/config"
)

func TestConnectionBudgetRejectsInvalidLimits(t *testing.T) {
	for _, values := range []map[string]string{
		{"VC_MYSQL_POOL_MAX_OPEN": "0"},
		{"VC_MYSQL_POOL_MAX_OPEN": "1"},
		{"VC_MYSQL_POOL_MAX_OPEN": "unknown"},
		{"VC_MYSQL_POOL_MAX_IDLE": "-1"},
	} {
		db, err := OpenConfigured(t.Context(), config.FromMap(values, nil), "not-a-dsn", Pool{MaxOpen: 64, MaxIdle: 16})
		if db != nil || err == nil {
			t.Fatalf("非法连接预算应在连接前报错: %v", values)
		}
	}
}
