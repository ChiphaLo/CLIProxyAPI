package adminhelper

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func claudeReauthorizationFixture(t *testing.T, handler http.HandlerFunc) *Service {
	t.Helper()
	dir := t.TempDir()
	vault := filepath.Join(dir, "vault.json")
	if err := os.WriteFile(vault, []byte(`{"claude_native":"core-key"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	previous := claudeReauthorizationOrigin
	claudeReauthorizationOrigin = server.URL + "/v1/claude/reauthorization"
	t.Cleanup(func() { claudeReauthorizationOrigin = previous })
	s, err := New(Paths{Keys: filepath.Join(dir, "keys.json"), Vault: vault, Lock: filepath.Join(dir, "lock"), Audit: filepath.Join(dir, "audit")})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func rawPayload(t *testing.T, value map[string]any) map[string]json.RawMessage {
	t.Helper()
	out := map[string]json.RawMessage{}
	for key, item := range value {
		raw, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		out[key] = raw
	}
	return out
}

func TestClaudeReauthorizationForwardsOnlyActionAndCallbackWithVaultKey(t *testing.T) {
	var seen []map[string]string
	s := claudeReauthorizationFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/claude/reauthorization" || r.Header.Get("Authorization") != "Bearer core-key" {
			t.Errorf("unexpected core request: %s %s %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]string
		if json.Unmarshal(raw, &body) != nil {
			t.Error("core received invalid JSON")
		}
		seen = append(seen, body)
		if body["action"] == "start" {
			_, _ = w.Write([]byte(`{"ok":true,"url":"https://claude.ai/oauth/authorize?state=s","expires_in":600}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
	start := s.dispatchContext(context.Background(), claudeReauthorizationOp, rawPayload(t, map[string]any{"action": "start"}))
	if start["ok"] != true || start["url"] != "https://claude.ai/oauth/authorize?state=s" || start["expires_in"] != 600 {
		t.Fatalf("start not relayed: %v", start)
	}
	callback := "http://localhost:54545/callback?code=c&state=s"
	done := s.dispatchContext(context.Background(), claudeReauthorizationOp, rawPayload(t, map[string]any{"action": "complete", "callback_url": callback}))
	if done["ok"] != true {
		t.Fatalf("complete not relayed: %v", done)
	}
	if len(seen) != 2 || len(seen[0]) != 1 || seen[1]["callback_url"] != callback || len(seen[1]) != 2 {
		t.Fatalf("unexpected bodies sent to the core: %v", seen)
	}
}

func TestClaudeReauthorizationRejectsExtraFieldsBeforeContactingCore(t *testing.T) {
	contacted := false
	s := claudeReauthorizationFixture(t, func(w http.ResponseWriter, r *http.Request) { contacted = true })
	for _, payload := range []map[string]any{
		{"action": "start", "account_id": "other"},
		{"action": "start", "callback_url": "http://localhost:54545/callback?code=c&state=s"},
		{"action": "complete"},
		{"action": "delete"},
		{"origin": "http://example.com"},
	} {
		if got := s.dispatchContext(context.Background(), claudeReauthorizationOp, rawPayload(t, payload)); got["ok"] != false {
			t.Fatalf("payload %v accepted: %v", payload, got)
		}
	}
	if contacted {
		t.Fatal("invalid request reached the Claude core")
	}
}

func TestClaudeReauthorizationRelaysOnlyWellFormedErrorCodes(t *testing.T) {
	reply := `{"ok":false,"error":"claude_login_wrong_account"}`
	s := claudeReauthorizationFixture(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(reply)) })
	start := rawPayload(t, map[string]any{"action": "start"})
	if got := s.dispatchContext(context.Background(), claudeReauthorizationOp, start); got["error"] != "claude_login_wrong_account" {
		t.Fatalf("error code not relayed: %v", got)
	}
	reply = `{"ok":false,"error":"<script>alert(1)</script>"}`
	if got := s.dispatchContext(context.Background(), claudeReauthorizationOp, start); got["error"] != "claude_login_unavailable" {
		t.Fatalf("unexpected error text relayed: %v", got)
	}
	reply = `{"ok":true}`
	if got := s.dispatchContext(context.Background(), claudeReauthorizationOp, start); got["ok"] != false {
		t.Fatalf("start without a login URL accepted: %v", got)
	}
}
