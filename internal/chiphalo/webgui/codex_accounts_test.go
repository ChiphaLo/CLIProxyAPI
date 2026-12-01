package webgui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCodexManagementRoutesRequireLoginAndCSRF(t *testing.T) {
	s, _ := fixtureServer(t)
	calls := []string{}
	s.options.Helper = probeHelperFunc(func(_ context.Context, op string, payload map[string]any) (map[string]any, error) {
		calls = append(calls, op)
		return map[string]any{"ok": true, "accounts": []any{}}, nil
	})
	token, err := s.auth.login("local", "fixture-password")
	if err != nil {
		t.Fatal(err)
	}
	request := func(method string, login, csrf bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/codex-accounts", strings.NewReader(`{"account_id":"one","enabled":false}`))
		r.Header.Set("Origin", s.options.Origin)
		if login {
			r.AddCookie(&http.Cookie{Name: "cpa_session", Value: token})
		}
		if csrf {
			r.Header.Set("X-CSRF-Token", s.auth.csrf(token))
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	if w := request("GET", false, false); w.Code != 401 {
		t.Fatal("unauthenticated inventory accepted", w.Code)
	}
	if w := request("PUT", true, false); w.Code != 403 {
		t.Fatal("CSRF bypass", w.Code)
	}
	if w := request("GET", true, false); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if w := request("PUT", true, true); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	r := httptest.NewRequest("GET", "/api/codex-accounts/models?account_id=two", nil)
	r.AddCookie(&http.Cookie{Name: "cpa_session", Value: token})
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if strings.Join(calls, ",") != "codex_accounts,update_codex_account,codex_account_models" {
		t.Fatal(calls)
	}
}

func TestCodexReauthorizationGUIRouteRequiresSameOriginSessionAndCSRF(t *testing.T) {
	s, _ := fixtureServer(t)
	calls := 0
	s.options.Helper = probeHelperFunc(func(_ context.Context, op string, payload map[string]any) (map[string]any, error) {
		calls++
		if op != "codex_reauthorization" || payload["account_id"] != "codex2" || payload["action"] != "start" {
			t.Fatal("GUI lost the exact account or OAuth action")
		}
		return map[string]any{"ok": true, "url": "https://auth.openai.com/oauth/authorize?state=fixture"}, nil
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
		r := httptest.NewRequest(tc.method, "/gui/api/codex-accounts/reauthorize", strings.NewReader(`{"account_id":"codex2","action":"start"}`))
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
			t.Fatalf("unexpected reauthorization response for %+v: %d %s", tc, w.Code, w.Body.String())
		}
	}
	if calls != 1 {
		t.Fatal("unauthorized request reached the credential helper")
	}
}
