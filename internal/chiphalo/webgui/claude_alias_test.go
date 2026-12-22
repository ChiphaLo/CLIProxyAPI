package webgui

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/quota"
)

func TestClaudeAliasIsCountedPricedOnceAndNotFlagged(t *testing.T) {
	s, clock := fixtureServer(t)
	now := clock.Unix()
	s.options.Helper = claudeFixtureHelper{quota.ClaudeSnapshot{ID: "claude_0123456789abcdef01234567", Prefix: "claude", Updated: now, Source: quota.ClaudeUsageURL,
		FiveHour: &quota.ClaudeWindow{Start: now - 100, Reset: now + 17900, Seconds: 18000, Used: 6, Remaining: 94}}}
	var doc map[string]any
	_ = readJSON(filepath.Join(s.options.Data, "gui.json"), 2097152, true, &doc)
	doc["prices"] = map[string]any{"claude/opus-5-6": map[string]any{"input": 8, "cached": .2, "write": 8, "output": 20}}
	if err := writeJSON(filepath.Join(s.options.Data, "gui.json"), doc); err != nil {
		t.Fatal(err)
	}
	row := func(age int64, model, routed, reported string) string {
		return fmt.Sprintf("{\"ts\":%d,\"model\":%q,\"routed_model\":%q,\"upstream_reported_model\":%q,\"model_mismatch\":true,\"input\":1000,\"cached\":600,\"write\":300,\"output\":10}\n", now-age, model, routed, reported)
	}
	raw := row(1, "claude/opus-5-6", "claude-opus-5-6", "claude-opus-5-6") +
		row(2, "claude/opus-5-6", "claude-opus-5-6", "claude-other") +
		row(3, "devin/opus-5-6", "opus-5-6", "opus-5-6")
	if err := os.WriteFile(s.options.Usage, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	rsp := httptest.NewRecorder()
	s.claudeAccountResponse(rsp, httptest.NewRequest("GET", "/gui/api/claude-account", nil))
	var got struct {
		Billing struct {
			Five claudePeriod `json:"five_hour"`
		}
	}
	// 100*8 + 300*8 + 600*0.2 + 10*20 = 3520 USD per million tokens, per call.
	if json.Unmarshal(rsp.Body.Bytes(), &got) != nil || got.Billing.Five.Requests != 2 || got.Billing.Five.CostUSD != .00704 || got.Billing.Five.UnpricedRequests != 0 {
		t.Fatal(rsp.Code, rsp.Body.String())
	}
	value, err := s.usage(url.Values{})
	if err != nil {
		t.Fatal(err)
	}
	recent := value["recent"].([]map[string]any)
	if len(recent) != 3 || recent[0]["model_mismatch"] != false || recent[1]["model_mismatch"] != true {
		t.Fatalf("wrong mismatch projection: %+v", recent)
	}
}
