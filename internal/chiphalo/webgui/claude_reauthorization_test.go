package webgui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClaudeReauthorizationGUIRouteRequiresSameOriginSessionAndCSRF(t *testing.T) {
	s, _ := fixtureServer(t)
	calls := 0
	s.options.Helper = probeHelperFunc(func(_ context.Context, op string, payload map[string]any) (map[string]any, error) {
		calls++
		if op != "claude_reauthorization" || payload["action"] != "start" || len(payload) != 1 {
			t.Fatalf("GUI forwarded an unexpected Claude login request: %s %v", op, payload)
		}
		return map[string]any{"ok": true, "url": "https://claude.ai/oauth/authorize?state=fixture", "expires_in": 600}, nil
	})
	token, err := s.auth.login("local", "fixture-password")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, origin string
		cookie, csrf   bool
		status         int
	}{
		{"POST", s.options.Origin, false, false, 401},
		{"POST", "https://foreign.example", true, true, 403},
		{"POST", s.options.Origin, true, false, 403},
		{"GET", s.options.Origin, true, true, 405},
		{"POST", s.options.Origin, true, true, 200},
	} {
		r := httptest.NewRequest(tc.method, "/gui/api/claude-account/reauthorize", strings.NewReader(`{"action":"start"}`))
		r.Header.Set("Origin", tc.origin)
		if tc.cookie {
			r.AddCookie(&http.Cookie{Name: "cpa_session", Value: token})
		}
		if tc.csrf {
			r.Header.Set("X-CSRF-Token", s.auth.csrf(token))
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected Claude reauthorization response for %+v: %d %s", tc, w.Code, w.Body.String())
		}
	}
	if calls != 1 {
		t.Fatal("unauthorized request reached the credential helper")
	}
}

func TestClaudeReauthorizationGUIRelaysHelperErrorCode(t *testing.T) {
	s, _ := fixtureServer(t)
	s.options.Helper = probeHelperFunc(func(_ context.Context, op string, payload map[string]any) (map[string]any, error) {
		if payload["callback_url"] != "http://localhost:54545/callback?code=c&state=s" {
			t.Fatal("callback was not forwarded unchanged")
		}
		return map[string]any{"ok": false, "error": "claude_login_wrong_account"}, nil
	})
	token, err := s.auth.login("local", "fixture-password")
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/gui/api/claude-account/reauthorize", strings.NewReader(`{"action":"complete","callback_url":"http://localhost:54545/callback?code=c&state=s"}`))
	r.Header.Set("Origin", s.options.Origin)
	r.AddCookie(&http.Cookie{Name: "cpa_session", Value: token})
	r.Header.Set("X-CSRF-Token", s.auth.csrf(token))
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 400 || !strings.Contains(w.Body.String(), `"claude_login_wrong_account"`) {
		t.Fatalf("helper error code not relayed: %d %s", w.Code, w.Body.String())
	}
}

func TestClaudeReauthorizationEntryMirrorsCodexEntry(t *testing.T) {
	page := string(index)
	for _, want := range []string{
		`const CLAUDE_NATIVE_PROVIDER='claude_native';`,
		`!creating&&p.id===CLAUDE_NATIVE_PROVIDER?`,
		`data-claude-reauth>重新授权</button>`,
		`placeholder="http://localhost:54545/callback?…"`,
		`if(editor.querySelector('[data-claude-reauth]')) bindClaudeReauthorization(editor);`,
		`api('/claude-account/reauthorize',`,
		`u.origin!=='https://claude.ai'||u.pathname!=='/oauth/authorize'`,
		// The Codex entry stays exactly as it was.
		`data-codex-reauth>重新授权</button>`,
		`api('/codex-accounts/reauthorize',`,
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("missing Claude reauthorization contract: %s", want)
		}
	}
}
