package service

import (
	"encoding/json"
	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"testing"
	"time"
)

func TestRiskOperationsEnforcedByFlash(t *testing.T) {
	ctx := t.Context()
	db, prefix := testkit.Redis(t)
	now := time.Now()
	r := NewFlashRisk(db, prefix, profilesFake{1: now.Add(-48 * time.Hour), 2: now.Add(-48 * time.Hour)})
	r.now = func() time.Time { return now }
	op := func(name string, in opsapi.RiskInput) any {
		t.Helper()
		b, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		v, err := r.Ops(ctx, name, 91, b)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	enabled := true
	op("risk-rule", opsapi.RiskInput{ID: "device", Threshold: 1, Enabled: &enabled})
	input := &marketing.FlashTokenReq{UserId: 1, DeviceId: "fixture", Ip: "127.0.0.1"}
	if err := r.Check(ctx, input); err != nil {
		t.Fatal(err)
	}
	input.UserId = 2
	if err := r.Check(ctx, input); !errs.Is(err, errFlashCrowded) {
		t.Fatal(err)
	}
	list := op("risk-events", opsapi.RiskInput{Limit: 20})
	hit := list.(map[string]any)["items"].([]map[string]any)[0]
	until := now.Add(time.Minute)
	op("risk-add", opsapi.RiskInput{EventID: hit["id"].(string), Kind: "device", Value: "fixture", Expires: &until, Reason: "测试"})
	if err := r.Check(ctx, input); !errs.Is(err, errFlashBlocked) {
		t.Fatal(err)
	}
	enabled = false
	op("risk-rule", opsapi.RiskInput{ID: "device", Threshold: 1, Enabled: &enabled})
	// 这个主体到期后不再申请资格，仅运营清单触发清理。
	key := prefix + "risk:block:device"
	if err := db.SAdd(ctx, key, "legacy-permanent").Err(); err != nil {
		t.Fatal(err)
	}
	now = until
	rows := op("risk-blocklist", opsapi.RiskInput{}).(map[string]any)["items"].([]map[string]any)
	if len(rows) != 1 || rows[0]["value"] != "legacy-permanent" {
		t.Fatal(rows)
	}
	if old, err := db.SIsMember(ctx, key, "fixture").Result(); err != nil || old {
		t.Fatal("旧版仍会封禁过期设备", err)
	}
	if meta, err := db.HExists(ctx, key+":meta", "fixture").Result(); err != nil || meta {
		t.Fatal("过期元数据未清理", err)
	}

	if err := r.Check(ctx, input); err != nil {
		t.Fatal("到期仍阻断", err)
	}
}
