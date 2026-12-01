package auth

import (
	"context"
	"errors"
	"maps"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/auth/codex"
)

type codexReauthorizationKey struct{}

func isCodexReauthorization(ctx context.Context) bool {
	return ctx != nil && ctx.Value(codexReauthorizationKey{}) == true
}

// ReplaceCodexOAuthGrant updates the outer grant of an existing file-backed
// credential. The caller must validate the member and the target file in check.
// It takes the same ownership and per-auth locks as automated refresh, and
// does not publish the new grant if durable persistence fails.
func (m *Manager) ReplaceCodexOAuthGrant(ctx context.Context, id string, epoch uint64, tokens codex.CodexTokenData, check func(current, replacement *Auth) error) (bool, error) {
	if m == nil || id == "" || epoch == 0 || check == nil || m.credentialRefreshDisabled.Load() {
		return false, errors.New("Codex reauthorization unavailable")
	}
	m.mu.RLock()
	guard, store := m.credentialRefreshGuard, m.store
	m.mu.RUnlock()
	if guard == nil || store == nil {
		return false, errors.New("Codex credential ownership or persistence unavailable")
	}
	unlock, err := m.lockRefreshContext(ctx, id)
	if err != nil {
		return false, err
	}
	defer unlock()
	release, err := guard(ctx)
	if err != nil || release == nil {
		return false, errors.New("Codex credential ownership unavailable")
	}
	defer release()
	ctx = context.WithValue(WithoutSkipPersist(ctx), codexReauthorizationKey{}, true)
	_, committed, err := m.Modify(ctx, id, epoch, func(a *Auth) error {
		if a.Provider != "codex" || a.Attributes[AttributeSourceBackend] != AuthSourceFile ||
			strings.EqualFold(strings.TrimSpace(a.Attributes["runtime_only"]), "true") ||
			IsConfigAPIKeyAuth(a) || IsPluginVirtualAuth(a) || IsCodexUseSIWC(a) || a.Metadata == nil {
			return errors.New("Codex reauthorization requires an existing standard OAuth credential")
		}
		current := a.Clone()
		a.Metadata = maps.Clone(a.Metadata)
		now := time.Now()
		a.Metadata["access_token"] = tokens.AccessToken
		a.Metadata["refresh_token"] = tokens.RefreshToken
		a.Metadata["id_token"] = tokens.IDToken
		// Validate the identity from the token exchange, not values supplied by
		// the browser. Preserve the casing of the existing email on disk.
		a.Metadata["email"] = tokens.Email
		a.Metadata["account_id"] = tokens.AccountID
		if errCheck := check(current, a); errCheck != nil {
			return errCheck
		}
		a.Metadata["email"] = current.Metadata["email"]
		a.Metadata["expired"] = tokens.Expire
		a.Metadata["last_refresh"] = now.Format(time.RFC3339)
		a.Metadata["plan_type"] = tokens.PlanType
		a.Storage = nil
		a.CodexRefreshPatch = codex.NewCredentialRefreshPatch(current.Metadata, a.Metadata, true, false)
		a.LastRefreshedAt = now
		a.NextRefreshAfter = time.Time{}
		a.ClearFileSnapshot()
		return nil
	})
	return committed, err
}
