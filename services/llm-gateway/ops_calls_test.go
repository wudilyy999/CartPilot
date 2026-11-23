package llmgateway

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

func TestOpsCallsPreserveUnknownMetering(t *testing.T) {
	g := Gateway{DB: testkit.MySQL(t, "migrations")}
	ctx := t.Context()
	_, err := g.DB.ExecContext(ctx, `INSERT INTO llm_call(call_id,run_id,subject,model,status,reserved_tokens,created_at,cost_micros) VALUES('ops-1','501','buyer:1','fixture','unknown',16,UTC_TIMESTAMP(3),NULL),('ops-2','501','buyer:1','fixture','succeeded',16,UTC_TIMESTAMP(3),0),('ops-3','502','buyer:2','unrelated','succeeded',16,UTC_TIMESTAMP(3),0),('eval:501:3','eval:501','ops:9','eval-model','succeeded',16,UTC_TIMESTAMP(3),11)`)
	if err != nil {
		t.Fatal(err)
	}
	v, err := g.OpsCalls(ctx, "run-calls", 1, []byte(`{"ID":501}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if !strings.Contains(s, `"cost_micros":null`) || !strings.Contains(s, `"cost_micros":0`) || strings.Contains(s, "unrelated") || strings.Contains(s, "buyer:") {
		t.Fatal(s)
	}
	v, err = g.OpsCalls(ctx, "eval-calls", 1, []byte(`{"ID":501}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, err = json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"case_id":"3"`) || !strings.Contains(string(raw), `"cost_micros":11`) || strings.Contains(string(raw), "fixture") {
		t.Fatal(string(raw))
	}

}
