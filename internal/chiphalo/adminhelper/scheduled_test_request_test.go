package adminhelper

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/MoeForge/moego/json"
)

func TestScheduledRequestThroughLocalGateway(t *testing.T) {
	var posts, response atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Error("gateway key not sent locally")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"claude/fixture"}]}`))
		case "POST /v1/responses":
			posts.Add(1)
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 4 || body["model"] != "claude/fixture" || body["input"] != "test message" || body["max_output_tokens"] != float64(64) || body["stream"] != false {
				t.Error("unexpected scheduled request")
			}
			switch response.Load() {
			case 429:
				w.WriteHeader(429)
				_, _ = w.Write([]byte(`{"error":"must not surface raw body"}`))
			case 201:
				_, _ = w.Write([]byte(`{"id":"resp_incomplete","status":"incomplete"}`))
			case 202:
				_, _ = w.Write([]byte(`{"id":"resp_limit","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[],"usage":{"output_tokens":64,"output_tokens_details":{"reasoning_tokens":64}}}`))
			case 203:
				_, _ = w.Write([]byte(`{"id":"resp_filter","status":"incomplete","incomplete_details":{"reason":"content_filter"}}`))
			case 204:
				_, _ = w.Write([]byte(`{"id":"resp_failed","status":"failed","incomplete_details":{"reason":"max_output_tokens"},"error":{"code":"upstream_error"}}`))
			case 302:
				http.Redirect(w, r, "/redirect", http.StatusFound)
			default:
				_, _ = w.Write([]byte(`{"id":"resp_ok","status":"completed"}`))
			}
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer gateway.Close()
	dir := t.TempDir()
	env := filepath.Join(dir, "gateway.env")
	if err := os.WriteFile(env, []byte("UNIFIED_GATEWAY_API_KEY='test-key'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := New(Paths{Keys: filepath.Join(dir, "keys"), Vault: filepath.Join(dir, "vault"), Lock: filepath.Join(dir, "lock"), Audit: filepath.Join(dir, "audit")})
	if err != nil {
		t.Fatal(err)
	}
	payload := map[string]json.RawMessage{"model": json.RawMessage(`"claude/fixture"`)}
	if v := s.dispatch(scheduledTestOp, payload); v["ok"] != false || posts.Load() != 0 {
		t.Fatalf("disabled helper ran test: %v", v)
	}
	if err := s.EnableScheduledTests(gateway.URL, env); err != nil {
		t.Fatal(err)
	}
	if v := s.dispatch(scheduledTestOp, map[string]json.RawMessage{"model": json.RawMessage(`"not-exposed"`)}); v["ok"] != false || posts.Load() != 0 {
		t.Fatalf("uncataloged test ran: %v", v)
	}
	if v := s.dispatch(scheduledTestOp, map[string]json.RawMessage{"model": payload["model"], "input": json.RawMessage(`"other"`)}); v["ok"] != false || posts.Load() != 0 {
		t.Fatalf("unexpected payload accepted: %v", v)
	}
	if v := s.dispatch(scheduledTestOp, payload); v["ok"] != true || v["http_status"] != 200 || posts.Load() != 1 {
		t.Fatalf("test did not complete: %v", v)
	}
	response.Store(429)
	if v := s.dispatch(scheduledTestOp, payload); v["ok"] != false || v["error"] != "gateway returned HTTP 429" || posts.Load() != 2 {
		t.Fatalf("upstream failure mishandled: %v", v)
	}
	response.Store(201)
	if v := s.dispatch(scheduledTestOp, payload); v["ok"] != false || v["error"] != "Responses request did not complete" {
		t.Fatalf("incomplete response accepted: %v", v)
	}
	response.Store(302)
	if v := s.dispatch(scheduledTestOp, payload); v["ok"] != false || posts.Load() != 4 {
		t.Fatalf("redirect mishandled: %v", v)
	}
	response.Store(202)
	if v := s.dispatch(scheduledTestOp, payload); v["ok"] != false || v["outcome"] != ScheduledTestBudgetLimited || v["http_status"] != 200 || posts.Load() != 5 {
		t.Fatalf("truncated reasoning was not recorded as a single inconclusive probe: %v", v)
	}
	response.Store(203)
	if v := s.dispatch(scheduledTestOp, payload); v["ok"] != false || v["outcome"] != nil || v["error"] != "Responses request stopped by content filter" {
		t.Fatalf("filtered response mistaken for budget truncation: %v", v)
	}
	response.Store(204)
	if v := s.dispatch(scheduledTestOp, payload); v["ok"] != false || v["outcome"] != nil || v["error"] != "invalid Responses result" {
		t.Fatalf("response with an error was not treated as a failure: %v", v)
	}
}
