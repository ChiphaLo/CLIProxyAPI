package api

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/gin-gonic/gin"
	claudeauth "github.com/router-for-me/CLIProxyAPI/v8/internal/auth/claude"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	sdkauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/auth"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

type claudeReauthStore struct {
	coreauth.Store
	reject bool
}

func (s *claudeReauthStore) Save(ctx context.Context, a *coreauth.Auth) (string, error) {
	if s.reject {
		return "", errors.New("simulated write failure")
	}
	return s.Store.Save(ctx, a)
}

type claudeReauthFixture struct {
	oauth *claudeReauthorization
	store *claudeReauthStore
	dir   string
	now   time.Time
}

func writeClaudeCredential(t *testing.T, dir, name string, metadata map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(metadata)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func newClaudeReauthFixture(t *testing.T, extra ...string) *claudeReauthFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	now := time.Now()
	writeClaudeCredential(t, dir, "claude-main.json", map[string]any{
		"type": "claude", "access_token": "old-access", "refresh_token": "old-refresh",
		"email": "owner@example.com", "account_uuid": "acct-1", "organization_uuid": "org-1",
		"expired": now.Add(-time.Hour).Format(time.RFC3339), "proxy_url": "socks5h://127.0.0.1:9050", "note": "preserve-me",
	})
	for _, name := range extra {
		writeClaudeCredential(t, dir, name, map[string]any{
			"type": "claude", "access_token": "other-access", "refresh_token": "other-refresh",
			"email": "other@example.com", "account_uuid": "acct-2",
		})
	}
	files := sdkauth.NewFileTokenStore()
	files.SetBaseDir(dir)
	store := &claudeReauthStore{Store: files}
	manager := coreauth.NewManager(store, nil, nil)
	if err := manager.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	oauth := &claudeReauthorization{
		manager: manager,
		config:  func() *config.Config { return &config.Config{} },
		authURL: func(_ *config.Config, state string, pkce *claudeauth.PKCECodes) (string, error) {
			link, _, err := claudeauth.NewClaudeAuth(nil).GenerateAuthURL(state, pkce)
			return link, err
		},
		now: func() time.Time { return now },
	}
	oauth.exchange = func(_ *config.Config, proxy string) claudeTokenExchange {
		if proxy != "socks5h://127.0.0.1:9050" {
			t.Fatalf("account proxy not used for the exchange: %q", proxy)
		}
		return func(_ context.Context, code, state string, pkce *claudeauth.PKCECodes) (*claudeauth.ClaudeAuthBundle, error) {
			if pkce == nil || pkce.CodeVerifier == "" || state == "" {
				t.Fatal("missing server-side PKCE verifier or state")
			}
			if code == "rejected-code" {
				return nil, errors.New("token exchange failed with status 400")
			}
			account, org := "acct-1", "org-1"
			switch code {
			case "wrong-account-code":
				account = "acct-2"
			case "wrong-org-code":
				org = "org-2"
			}
			return &claudeauth.ClaudeAuthBundle{TokenData: claudeauth.ClaudeTokenData{
				AccessToken: "new-access", RefreshToken: "new-refresh", Email: "owner@example.com",
				AccountUUID: account, OrganizationUUID: org, Expire: now.Add(8 * time.Hour).Format(time.RFC3339),
			}, DeviceIDs: []string{"replacement-device"}}, nil
		}
	}
	return &claudeReauthFixture{oauth: oauth, store: store, dir: dir, now: now}
}

func (f *claudeReauthFixture) post(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/claude/reauthorization", bytes.NewReader(raw))
	f.oauth.serve(c)
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected status %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "new-access") || strings.Contains(w.Body.String(), "new-refresh") || strings.Contains(w.Body.String(), "old-refresh") {
		t.Fatal("reauthorization exposed token material")
	}
	out := map[string]any{}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *claudeReauthFixture) start(t *testing.T) string {
	t.Helper()
	out := f.post(t, map[string]any{"action": "start"})
	link, _ := out["url"].(string)
	u, err := url.Parse(link)
	if out["ok"] != true || err != nil || u.Host != "claude.ai" || u.Path != "/oauth/authorize" ||
		u.Query().Get("code_challenge_method") != "S256" || u.Query().Get("code_challenge") == "" ||
		u.Query().Get("redirect_uri") != claudeauth.RedirectURI || u.Query().Get("state") == "" {
		t.Fatalf("invalid authorization link: %v", out)
	}
	return u.Query().Get("state")
}

func (f *claudeReauthFixture) complete(t *testing.T, state, code string) map[string]any {
	t.Helper()
	callback := claudeauth.RedirectURI + "?" + url.Values{"code": {code}, "state": {state}}.Encode()
	return f.post(t, map[string]any{"action": "complete", "callback_url": callback})
}

func (f *claudeReauthFixture) disk(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.dir, "claude-main.json"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *claudeReauthFixture) memory(t *testing.T) *coreauth.Auth {
	t.Helper()
	for _, a := range f.oauth.manager.List() {
		if a.Metadata["account_uuid"] == "acct-1" {
			return a
		}
	}
	t.Fatal("Claude credential missing from the manager")
	return nil
}

func TestClaudeReauthorizationReplacesGrantOfSameAccount(t *testing.T) {
	f := newClaudeReauthFixture(t)
	state := f.start(t)
	if out := f.complete(t, state, "good-code"); out["ok"] != true {
		t.Fatalf("reauthorization failed: %v", out)
	}
	disk := f.disk(t)
	if disk["access_token"] != "new-access" || disk["refresh_token"] != "new-refresh" ||
		disk["account_uuid"] != "acct-1" || disk["organization_uuid"] != "org-1" ||
		disk["note"] != "preserve-me" || disk["email"] != "owner@example.com" || disk["type"] != "claude" {
		t.Fatalf("credential not replaced in place: %v", disk)
	}
	if _, replaced := disk["claude_device_ids"]; replaced {
		t.Fatal("device identity from the new login replaced the existing one")
	}
	if expire, _ := time.Parse(time.RFC3339, disk["expired"].(string)); !expire.After(f.now) {
		t.Fatal("expiry not updated")
	}
	if a := f.memory(t); a.Metadata["access_token"] != "new-access" || a.Metadata["refresh_token"] != "new-refresh" {
		t.Fatal("running core still uses the old grant")
	}
	if out := f.complete(t, state, "good-code"); out["error"] != "claude_login_expired_or_mismatch" {
		t.Fatalf("login state was reusable: %v", out)
	}
}

func TestClaudeReauthorizationRefusesOtherAccountOrOrganization(t *testing.T) {
	for code, want := range map[string]string{
		"wrong-account-code": "claude_login_wrong_account",
		"wrong-org-code":     "claude_login_wrong_organization",
		"rejected-code":      "claude_token_exchange_failed",
	} {
		f := newClaudeReauthFixture(t)
		before := f.disk(t)
		if out := f.complete(t, f.start(t), code); out["ok"] != false || out["error"] != want {
			t.Fatalf("%s: got %v, want %s", code, out, want)
		}
		after := f.disk(t)
		if after["access_token"] != before["access_token"] || after["refresh_token"] != before["refresh_token"] {
			t.Fatalf("%s: credential changed after a refused login", code)
		}
		if f.memory(t).Metadata["refresh_token"] != "old-refresh" {
			t.Fatalf("%s: running core changed after a refused login", code)
		}
	}
}

func TestClaudeReauthorizationDoesNotPublishUnsavedGrant(t *testing.T) {
	f := newClaudeReauthFixture(t)
	f.store.reject = true
	if out := f.complete(t, f.start(t), "good-code"); out["error"] != "claude_credential_update_unconfirmed" {
		t.Fatalf("unsaved grant reported as success: %v", out)
	}
	if f.memory(t).Metadata["refresh_token"] != "old-refresh" {
		t.Fatal("grant published although it was not saved")
	}
}

func TestClaudeReauthorizationValidatesRequestAndCallback(t *testing.T) {
	f := newClaudeReauthFixture(t)
	for _, body := range []map[string]any{
		{"action": "delete"},
		{"action": "start", "callback_url": "http://localhost:54545/callback?code=c&state=s"},
		{"action": "start", "account_id": "acct-2"},
	} {
		if out := f.post(t, body); out["error"] != "invalid_claude_login" {
			t.Fatalf("request %v accepted: %v", body, out)
		}
	}
	state := f.start(t)
	for _, callback := range []string{
		"https://localhost:54545/callback?code=c&state=" + state,
		"http://evil.example/callback?code=c&state=" + state,
		"http://localhost:54545/other?code=c&state=" + state,
		"http://localhost:54545/callback?error=access_denied&code=c&state=" + state,
		"http://localhost:54545/callback?code=c#" + state,
	} {
		if out := f.post(t, map[string]any{"action": "complete", "callback_url": callback}); out["error"] != "invalid_claude_callback" {
			t.Fatalf("callback %q accepted: %v", callback, out)
		}
	}
	if out := f.complete(t, "not-the-state", "good-code"); out["error"] != "claude_login_expired_or_mismatch" {
		t.Fatalf("foreign state accepted: %v", out)
	}
	f.now = f.now.Add(claudeLoginTTL + time.Second)
	late := f.now
	f.oauth.now = func() time.Time { return late }
	if out := f.complete(t, state, "good-code"); out["error"] != "claude_login_expired_or_mismatch" {
		t.Fatalf("expired login accepted: %v", out)
	}
}

func TestClaudeReauthorizationRefusesAmbiguousCore(t *testing.T) {
	f := newClaudeReauthFixture(t, "claude-second.json")
	if out := f.post(t, map[string]any{"action": "start"}); out["error"] != "claude_account_ambiguous" {
		t.Fatalf("ambiguous core accepted: %v", out)
	}
}
