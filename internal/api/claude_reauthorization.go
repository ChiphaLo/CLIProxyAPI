package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/gin-gonic/gin"
	claudeauth "github.com/router-for-me/CLIProxyAPI/v8/internal/auth/claude"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/misc"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const claudeLoginTTL = 10 * time.Minute

type claudeTokenExchange func(ctx context.Context, code, state string, pkce *claudeauth.PKCECodes) (*claudeauth.ClaudeAuthBundle, error)

type claudeLoginSession struct {
	state    string
	pkce     *claudeauth.PKCECodes
	expires  time.Time
	authID   string
	epoch    uint64
	inFlight bool
}

// claudeReauthorization lets the GUI replace the OAuth grant of the single
// Claude account in an isolated core, the way Claude Code logs in: the browser
// signs in, and the caller pastes back the localhost callback address. The
// core never fetches that address and never creates or switches accounts.
type claudeReauthorization struct {
	manager  *auth.Manager
	config   func() *config.Config
	mu       sync.Mutex
	login    *claudeLoginSession
	exchange func(cfg *config.Config, proxyURL string) claudeTokenExchange
	authURL  func(cfg *config.Config, state string, pkce *claudeauth.PKCECodes) (string, error)
	now      func() time.Time
}

func newClaudeReauthorization(s *Server) *claudeReauthorization {
	return &claudeReauthorization{
		manager: s.handlers.AuthManager,
		config:  func() *config.Config { return s.cfg },
		exchange: func(cfg *config.Config, proxyURL string) claudeTokenExchange {
			return claudeauth.NewClaudeAuthWithProxyURL(cfg, proxyURL).ExchangeCodeForTokens
		},
		authURL: func(cfg *config.Config, state string, pkce *claudeauth.PKCECodes) (string, error) {
			link, _, err := claudeauth.NewClaudeAuth(cfg).GenerateAuthURL(state, pkce)
			return link, err
		},
		now: time.Now,
	}
}

type claudeLoginRequest struct {
	Action   string `json:"action"`
	Callback string `json:"callback_url,omitempty"`
}

func (s *claudeReauthorization) serve(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	fail := func(message string) { c.JSON(http.StatusOK, gin.H{"ok": false, "error": message}) }
	var in claudeLoginRequest
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 12*1024))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF ||
		(in.Action != "start" && in.Action != "complete") || (in.Action == "start" && in.Callback != "") {
		fail("invalid_claude_login")
		return
	}
	current, err := s.target()
	if err != nil {
		fail(err.Error())
		return
	}
	if in.Action == "start" {
		link, errStart := s.start(current)
		if errStart != nil {
			fail(errStart.Error())
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true, "url": link, "expires_in": int(claudeLoginTTL.Seconds())})
		return
	}
	if errComplete := s.complete(c.Request.Context(), in.Callback, current); errComplete != nil {
		fail(errComplete.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

// target selects the one enabled Claude OAuth account, as the quota route does.
// An isolated core with several accounts is ambiguous and is refused.
func (s *claudeReauthorization) target() (*auth.Auth, error) {
	if s.manager == nil {
		return nil, errors.New("claude_login_unavailable")
	}
	var selected *auth.Auth
	for _, a := range s.manager.List() {
		if !strings.EqualFold(strings.TrimSpace(a.Provider), "claude") || a.Disabled || a.AuthKind() != auth.AuthKindOAuth {
			continue
		}
		if selected != nil {
			return nil, errors.New("claude_account_ambiguous")
		}
		selected = a
	}
	if selected == nil {
		return nil, errors.New("claude_login_unavailable")
	}
	if identity, _ := selected.Metadata["account_uuid"].(string); strings.TrimSpace(identity) == "" {
		return nil, errors.New("claude_account_identity_unavailable")
	}
	return selected, nil
}

func (s *claudeReauthorization) start(a *auth.Auth) (string, error) {
	pkce, errPKCE := claudeauth.GeneratePKCECodes()
	state, errState := misc.GenerateRandomState()
	if errPKCE != nil || errState != nil {
		return "", errors.New("claude_login_unavailable")
	}
	link, err := s.authURL(s.config(), state, pkce)
	if err != nil {
		return "", errors.New("claude_login_unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.login != nil && s.login.inFlight {
		return "", errors.New("claude_login_busy")
	}
	s.login = &claudeLoginSession{state: state, pkce: pkce, expires: s.now().Add(claudeLoginTTL), authID: a.ID, epoch: a.RegistrationEpoch}
	return link, nil
}

// parseClaudeCallback reads only the code and state. CPA never fetches the URL.
func parseClaudeCallback(raw string) (state, code string, ok bool) {
	if len(raw) > 8192 {
		return "", "", false
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "http" || u.Host != "localhost:54545" || u.User != nil ||
		u.EscapedPath() != "/callback" || u.Fragment != "" {
		return "", "", false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q["state"]) != 1 || len(q["code"]) != 1 || q.Has("error") {
		return "", "", false
	}
	state, code = q.Get("state"), q.Get("code")
	return state, code, state != "" && code != "" && !strings.ContainsAny(code, "#\r\n\x00")
}

func (s *claudeReauthorization) reserve(state string, a *auth.Auth) (*claudeLoginSession, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	login := s.login
	if login == nil || login.inFlight || login.state != state || !s.now().Before(login.expires) ||
		login.authID != a.ID || login.epoch != a.RegistrationEpoch {
		return nil, false
	}
	login.inFlight = true
	return login, true
}

func (s *claudeReauthorization) release(login *claudeLoginSession) {
	s.mu.Lock()
	if s.login == login {
		s.login = nil
	}
	s.mu.Unlock()
}

func metadataText(a *auth.Auth, key string) string {
	if a == nil || a.Metadata == nil {
		return ""
	}
	value, _ := a.Metadata[key].(string)
	return strings.TrimSpace(value)
}

func (s *claudeReauthorization) complete(ctx context.Context, callback string, a *auth.Auth) error {
	state, code, valid := parseClaudeCallback(callback)
	if !valid {
		return errors.New("invalid_claude_callback")
	}
	login, ok := s.reserve(state, a)
	if !ok {
		return errors.New("claude_login_expired_or_mismatch")
	}
	defer s.release(login)

	proxy := a.ProxyURL
	cfg := s.config()
	exchangeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	bundle, err := s.exchange(cfg, proxy)(exchangeCtx, code, state, login.pkce)
	if err != nil || bundle == nil {
		if err != nil {
			log.Warnf("claude reauthorization: token exchange failed: %v", err)
		}
		return errors.New("claude_token_exchange_failed")
	}
	tokens := bundle.TokenData
	expires, err := time.Parse(time.RFC3339, tokens.Expire)
	if err != nil || !s.now().Before(expires) || tokens.AccessToken == "" || tokens.RefreshToken == "" ||
		strings.TrimSpace(tokens.AccountUUID) == "" {
		return errors.New("claude_token_exchange_failed")
	}
	if !s.now().Before(login.expires) {
		return errors.New("claude_login_expired_or_mismatch")
	}
	identityMismatch := errors.New("claude_login_wrong_account")
	var mismatch error
	saved, err := s.manager.ReplaceClaudeOAuthGrant(ctx, login.authID, login.epoch, auth.ClaudeOAuthGrant{
		AccessToken: tokens.AccessToken, RefreshToken: tokens.RefreshToken, Expire: tokens.Expire,
		AccountUUID: tokens.AccountUUID, OrganizationUUID: tokens.OrganizationUUID,
	}, func(current, replacement *auth.Auth) error {
		if metadataText(current, "account_uuid") == "" || metadataText(current, "account_uuid") != metadataText(replacement, "account_uuid") {
			mismatch = identityMismatch
			return identityMismatch
		}
		if before, after := metadataText(current, "organization_uuid"), metadataText(replacement, "organization_uuid"); before != "" && after != "" && before != after {
			mismatch = errors.New("claude_login_wrong_organization")
			return identityMismatch
		}
		return nil
	})
	if errors.Is(err, identityMismatch) {
		log.Warnf("claude reauthorization rejected: %v", mismatch)
		return mismatch
	}
	if err != nil || !saved {
		if err != nil {
			log.Warnf("claude reauthorization: credential update failed: %v", err)
		}
		return errors.New("claude_credential_update_unconfirmed")
	}
	return nil
}
