package gateway

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/auth/codex"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/durableauth"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	sdkauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/auth"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

type reauthorizationStore struct {
	coreauth.Store
	reject bool
}

func (s *reauthorizationStore) Save(ctx context.Context, auth *coreauth.Auth) (string, error) {
	if s.reject {
		return "", errors.New("simulated write failure")
	}
	return s.Store.Save(ctx, auth)
}

func TestCodexReauthorizationBindsMemberAndUpdatesOnlyItsCredential(t *testing.T) {
	live, fixture, _ := liveFixture(t)
	cfg := filepath.Join(live.paths.ConfigDir, "cliproxyapi.yaml")
	if err := os.WriteFile(cfg, []byte("api-keys: [fixture]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	first, second := fixture.auths["codex"], fixture.auths["codex2"]
	secondPath := filepath.Join(live.paths.AuthDir, second.ID)
	second.Metadata["note"] = "preserve-me"
	second.Metadata["proxy_url"] = "socks5h://127.0.0.1:8080"
	raw, _ := json.Marshal(second.Metadata)
	atomicIdentityWrite(t, secondPath, raw)
	firstPath := filepath.Join(live.paths.AuthDir, first.ID)
	firstRaw, err := os.ReadFile(firstPath)
	if err != nil {
		t.Fatal(err)
	}
	checkUnchanged := func(path string, expected []byte) {
		t.Helper()
		if after, errRead := os.ReadFile(path); errRead != nil || !bytes.Equal(after, expected) {
			t.Fatal("credential file changed unexpectedly:", filepath.Base(path), errRead)
		}
	}
	files := sdkauth.NewFileTokenStore()
	files.SetBaseDir(live.paths.AuthDir)
	store := &reauthorizationStore{Store: files}
	if runtime.GOOS == "linux" {
		health := filepath.Join(t.TempDir(), "oauth-health")
		if err := os.Mkdir(health, 0700); err != nil {
			t.Fatal(err)
		}
		durable, errOpen := durableauth.Open(live.paths.AuthDir, health, files, false)
		if errOpen != nil {
			t.Fatal(errOpen)
		}
		store.Store = durable
	}
	manager := coreauth.NewManager(store, nil, nil)
	held := false
	if err := manager.SetCredentialRefreshGuard(func(context.Context) (func(), error) {
		if held {
			t.Fatal("ownership barrier reentered")
		}
		held = true
		return func() { held = false }, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.Load(t.Context()); err != nil {
		t.Fatal(err)
	}
	oauth := newCodexReauthorization(live, cfg, manager)
	now := time.Now()
	oauth.now = func() time.Time { return now }
	exchanges := 0
	oauth.exchange = func(_ *config.Config, proxy string) codexTokenExchange {
		if proxy != second.Metadata["proxy_url"] {
			t.Fatal("account proxy not preserved")
		}
		return func(_ context.Context, code string, pkce *codex.PKCECodes) (*codex.CodexAuthBundle, error) {
			exchanges++
			if pkce == nil || pkce.CodeVerifier == "" {
				t.Fatal("missing server-side PKCE verifier")
			}
			member := second
			if code == "wrong-member-code" {
				member = first
			}
			account := "same-team"
			if code == "wrong-workspace-code" {
				account = "another-team"
			}
			return &codex.CodexAuthBundle{TokenData: codex.CodexTokenData{
				AccessToken: "fixture-access", RefreshToken: "fixture-refresh", AccountID: account,
				IDToken: member.Metadata["id_token"].(string), Email: member.Metadata["email"].(string),
				Expire: now.Add(240 * time.Hour).Format(time.RFC3339), PlanType: "team",
			}}, nil
		}
	}
	post := func(in codexLoginRequest) map[string]any {
		t.Helper()
		body, _ := json.Marshal(in)
		w := httptest.NewRecorder()
		oauth.serve(w, httptest.NewRequest(http.MethodPost, "/codex-reauthorization", bytes.NewReader(body)))
		result := make(map[string]any)
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || strings.Contains(w.Body.String(), "fixture-access") || strings.Contains(w.Body.String(), "fixture-refresh") {
			t.Fatal("reauthorization exposed data outside its response contract")
		}
		return result
	}
	start := func(id string) string {
		t.Helper()
		out := post(codexLoginRequest{Account: id, Action: "start"})
		link, _ := out["url"].(string)
		u, err := url.Parse(link)
		if out["ok"] != true || err != nil || u.Host != "auth.openai.com" || u.Query().Get("code_challenge_method") != "S256" ||
			u.Query().Get("code_challenge") == "" || u.Query().Get("state") == "" {
			t.Fatal("invalid authorization link")
		}
		return u.Query().Get("state")
	}
	complete := func(id, state, code string) map[string]any {
		t.Helper()
		return post(codexLoginRequest{Account: id, Action: "complete", Callback: codex.RedirectURI + "?" + url.Values{"code": {code}, "state": {state}}.Encode()})
	}
	state := start("codex2-member")
	if out := complete("codex-member", state, "valid-code"); out["error"] != "codex_login_expired_or_mismatch" || exchanges != 0 {
		t.Fatal("another account accepted the session")
	}
	for code, want := range map[string]string{"wrong-member-code": "codex_login_wrong_email", "wrong-workspace-code": "codex_login_wrong_workspace"} {
		if out := complete("codex2-member", state, code); out["error"] != want {
			t.Fatal("wrong identity not rejected:", out)
		}
		checkUnchanged(secondPath, raw)
		state = start("codex2-member")
	}
	now = now.Add(codexLoginTTL)
	if out := complete("codex2-member", state, "valid-code"); out["error"] != "codex_login_expired_or_mismatch" || exchanges != 2 {
		t.Fatal("expired session exchanged its code")
	}
	state = start("codex2-member")
	store.reject = true
	if out := complete("codex2-member", state, "valid-code"); out["error"] != "codex_credential_update_unconfirmed" {
		t.Fatal("failed persistence reported success:", out)
	}
	checkUnchanged(secondPath, raw)
	if current, _ := manager.GetByID(second.ID); current.Metadata["access_token"] != nil {
		t.Fatal("unpersisted grant published in runtime")
	}
	store.reject = false
	state = start("codex2-member")
	if out := complete("codex2-member", state, "valid-code"); out["ok"] != true || held {
		t.Fatal("update was not durably adopted:", out)
	}
	if out := complete("codex2-member", state, "valid-code"); out["ok"] == true || exchanges != 4 {
		t.Fatal("session accepted a replay")
	}
	checkUnchanged(firstPath, firstRaw)
	after, err := os.ReadFile(secondPath)
	var saved map[string]any
	if err != nil || json.Unmarshal(after, &saved) != nil || saved["prefix"] != "codex2" || saved["note"] != "preserve-me" ||
		saved["proxy_url"] != second.Metadata["proxy_url"] || saved["refresh_token"] != "fixture-refresh" {
		t.Fatal("wrong path or original account settings were lost")
	}
	if current, _ := manager.GetByID(second.ID); current.Metadata["access_token"] != "fixture-access" {
		t.Fatal("new grant was not adopted live")
	}
}

func TestCodexReauthorizationRejectsUnexpectedCallbackTargets(t *testing.T) {
	for _, url := range []string{
		"https://localhost:1455/auth/callback?code=x&state=y",
		"http://localhost:1455@evil.invalid/auth/callback?code=x&state=y",
		"http://localhost:1456/auth/callback?code=x&state=y",
		"http://localhost:1455/auth/callback?code=x&state=y&state=z",
		"http://localhost:1455/auth/callback?error=access_denied&code=x&state=y",
	} {
		if _, _, ok := parseCodexCallback(url); ok {
			t.Fatal("unexpected callback accepted:", url)
		}
	}
}
