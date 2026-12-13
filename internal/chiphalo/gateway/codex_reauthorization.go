package gateway

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/auth/codex"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/accounts"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/configbundle"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/privatefile"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/misc"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const codexLoginTTL = 10 * time.Minute

type codexTokenExchange func(context.Context, string, *codex.PKCECodes) (*codex.CodexAuthBundle, error)

type codexLoginSession struct {
	registry *accounts.Registry
	state    string
	pkce     *codex.PKCECodes
	expires  time.Time
	authID   string
	epoch    uint64
	inFlight bool
}

type codexReauthorization struct {
	live       *LiveProfile
	configPath string
	manager    *coreauth.Manager
	mu         sync.Mutex
	sessions   map[string]*codexLoginSession
	exchange   func(*config.Config, string) codexTokenExchange
	now        func() time.Time
}

func newCodexReauthorization(l *LiveProfile, configPath string, manager *coreauth.Manager) *codexReauthorization {
	return &codexReauthorization{
		live: l, configPath: configPath, manager: manager, sessions: make(map[string]*codexLoginSession),
		now: time.Now,
		exchange: func(cfg *config.Config, proxy string) codexTokenExchange {
			return codex.NewCodexAuthWithProxyURL(cfg, proxy).ExchangeCodeForTokens
		},
	}
}

type codexLoginRequest struct {
	Account  string `json:"account_id"`
	Action   string `json:"action"`
	Callback string `json:"callback_url,omitempty"`
}

func (s *codexReauthorization) serve(w http.ResponseWriter, r *http.Request) {
	fail := func(message string) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": message})
	}
	var in codexLoginRequest
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 12*1024))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF || in.Account == "" || len(in.Account) > 256 ||
		(in.Action != "start" && in.Action != "complete") || (in.Action == "start" && in.Callback != "") {
		fail("invalid_codex_login")
		return
	}
	registry, bound, current := s.target(in.Account)
	if current == nil {
		fail("codex_login_unavailable")
		return
	}
	if in.Action == "start" {
		link, err := s.start(in.Account, registry, current)
		if err != nil {
			fail(err.Error())
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "url": link, "expires_in": int(codexLoginTTL.Seconds())})
		return
	}
	if err := s.complete(r.Context(), in, registry, bound, current); err != nil {
		fail(err.Error())
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func (s *codexReauthorization) target(id string) (*accounts.Registry, accounts.Binding, *coreauth.Auth) {
	if _, err := os.Lstat(filepath.Join(s.live.paths.ConfigDir, configbundle.FenceName)); !os.IsNotExist(err) {
		return nil, accounts.Binding{}, nil
	}
	p, err := s.live.Refresh()
	if err != nil {
		return nil, accounts.Binding{}, nil
	}
	for _, b := range p.Accounts.Bindings() {
		if b.ID != id {
			continue
		}
		a, ok := s.manager.GetByID(b.AuthID)
		if ok && p.Accounts.ValidateCredentialIdentity(a) == nil && !coreauth.IsCodexUseSIWC(a) &&
			filepath.Clean(a.Attributes[coreauth.AttributePath]) == filepath.Join(s.live.paths.AuthDir, b.AuthFile) {
			return p.Accounts, b, a
		}
		break
	}
	return nil, accounts.Binding{}, nil
}

func (s *codexReauthorization) start(id string, registry *accounts.Registry, a *coreauth.Auth) (string, error) {
	pkce, errPKCE := codex.GeneratePKCECodes()
	state, errState := misc.GenerateRandomState()
	if errPKCE != nil || errState != nil {
		return "", errors.New("codex_login_unavailable")
	}
	link, err := codex.NewCodexAuth(nil).GenerateAuthURL(state, pkce)
	if err != nil {
		return "", errors.New("codex_login_unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for id, old := range s.sessions {
		if !old.inFlight && !now.Before(old.expires) {
			delete(s.sessions, id)
		}
	}
	if old := s.sessions[id]; (old != nil && old.inFlight) || (old == nil && len(s.sessions) >= 128) {
		return "", errors.New("codex_login_busy")
	}
	s.sessions[id] = &codexLoginSession{registry: registry, state: state, pkce: pkce, expires: now.Add(codexLoginTTL), authID: a.ID, epoch: a.RegistrationEpoch}
	return link, nil
}

// The URL is only parsed for the code and state. CPA never fetches it.
func parseCodexCallback(raw string) (state, code string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "http" || u.Host != "localhost:1455" || u.User != nil ||
		u.EscapedPath() != "/auth/callback" || u.Fragment != "" || len(raw) > 8192 {
		return "", "", false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q["state"]) != 1 || len(q["code"]) != 1 || q.Has("error") {
		return "", "", false
	}
	state, code = q.Get("state"), q.Get("code")
	return state, code, state != "" && code != "" && !strings.ContainsAny(code, "\r\n\x00")
}

func (s *codexReauthorization) reserve(id, state string, a *coreauth.Auth) (*codexLoginSession, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	login := s.sessions[id]
	if login == nil || login.inFlight || login.state != state || !s.now().Before(login.expires) ||
		login.authID != a.ID || login.epoch != a.RegistrationEpoch || login.registry.ValidateCredentialIdentity(a) != nil {
		return nil, false
	}
	login.inFlight = true
	return login, true
}

func (s *codexReauthorization) complete(ctx context.Context, in codexLoginRequest, registry *accounts.Registry, b accounts.Binding, a *coreauth.Auth) error {
	state, code, valid := parseCodexCallback(in.Callback)
	if !valid {
		return errors.New("invalid_codex_callback")
	}
	login, ok := s.reserve(in.Account, state, a)
	if !ok {
		return errors.New("codex_login_expired_or_mismatch")
	}
	defer func() {
		s.mu.Lock()
		delete(s.sessions, in.Account)
		s.mu.Unlock()
	}()

	raw, err := privatefile.Read(s.configPath, 4*1024*1024, true)
	if err != nil {
		return errors.New("codex_login_unavailable")
	}
	cfg, err := config.ParseConfigBytes(raw)
	if err != nil {
		return errors.New("codex_login_unavailable")
	}
	exchangeCtx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	bundle, err := s.exchange(cfg, a.ProxyURL)(exchangeCtx, code, login.pkce)
	if err != nil || bundle == nil {
		return errors.New("codex_token_exchange_failed")
	}
	tokens := bundle.TokenData
	expires, err := time.Parse(time.RFC3339, tokens.Expire)
	if err != nil || !s.now().Before(expires) || tokens.IDToken == "" || tokens.AccessToken == "" || tokens.RefreshToken == "" {
		return errors.New("codex_token_exchange_failed")
	}
	validIdentity := registry.ValidateCredentialIdentity
	identityMismatch := errors.New("codex_login_wrong_account")
	var mismatch error
	if !s.now().Before(login.expires) {
		return errors.New("codex_login_expired_or_mismatch")
	}
	saved, err := s.manager.ReplaceCodexOAuthGrant(ctx, b.AuthID, login.epoch, tokens, func(current, replacement *coreauth.Auth) error {
		if validIdentity(current) != nil {
			return identityMismatch
		}
		if reason := accounts.IdentityDifference(current.Metadata, replacement.Metadata); reason != "" {
			mismatch = errors.New("codex_login_wrong_" + reason)
			log.Warnf("codex reauthorization rejected for %s: %s differs (plan=%s)", b.Prefix, reason, tokens.PlanType)
			return identityMismatch
		}
		if validIdentity(replacement) != nil {
			return identityMismatch
		}
		fresh, binding, active := s.target(in.Account)
		if active == nil || binding.AuthID != b.AuthID || fresh.ValidateCredentialIdentity(replacement) != nil {
			return identityMismatch
		}
		return nil
	})
	if errors.Is(err, identityMismatch) {
		if mismatch != nil {
			return mismatch
		}
		return identityMismatch
	}
	if err != nil || !saved {
		return errors.New("codex_credential_update_unconfirmed")
	}
	return nil
}
