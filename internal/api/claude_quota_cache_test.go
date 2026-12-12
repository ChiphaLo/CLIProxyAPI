package api

import (
	"encoding/json"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/quota"
	"net/http/httptest"
	"testing"
)

func TestClaudeQuotaCacheRateLimit(t *testing.T) {
	q := claudeQuotaCache{id: "one"}
	read := func(now int64, status int) quota.ClaudeSnapshot {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		q.reply(c, now)
		var got quota.ClaudeSnapshot
		if w.Code != status || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return got
	}
	limit := &quota.ClaudeRateLimit{RetryAfter: "920"}
	q.record(quota.ClaudeSnapshot{}, limit, 100)
	read(101, 429)
	if q.next != 1020 {
		t.Fatal(q.next)
	}
	v := quota.ClaudeSnapshot{ID: "one", Updated: 1020, FiveHour: &quota.ClaudeWindow{Reset: 1100}, Weekly: &quota.ClaudeWindow{Reset: 9000}}
	q.record(v, nil, 1020)
	if q.next != 1100 || read(1021, 200).Stale {
		t.Fatal("fresh cache")
	}
	q.record(quota.ClaudeSnapshot{}, &quota.ClaudeRateLimit{}, 1100)
	got := read(1101, 200)
	if q.next != 1700 || !got.Stale || !got.RateLimited || got.Updated != 1020 || got.FiveHour != nil || got.Weekly == nil {
		t.Fatal(got)
	}
	read(4620, 429)
	q.id = "two"
	read(1102, 429)
}
