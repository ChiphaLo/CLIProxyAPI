package auth

import (
	"context"
	"errors"
	"maps"
	"strings"
	"time"
)

type claudeReauthorizationKey struct{}

// ClaudeOAuthGrant is the result of a Claude authorization-code exchange.
type ClaudeOAuthGrant struct {
	AccessToken      string
	RefreshToken     string
	Expire           string
	AccountUUID      string
	OrganizationUUID string
}

func isClaudeReauthorization(ctx context.Context) bool {
	return ctx != nil && ctx.Value(claudeReauthorizationKey{}) == true
}

// ReplaceClaudeOAuthGrant replaces the OAuth grant of an existing Claude
// credential in place. The caller must validate the account identity in check.
// It takes the same per-auth refresh lock (and the host ownership guard when
// one is installed) as automated refresh, keeps the device identity and other
// metadata, and does not publish the new grant if durable persistence fails.
func (m *Manager) ReplaceClaudeOAuthGrant(ctx context.Context, id string, epoch uint64, tokens ClaudeOAuthGrant, check func(current, replacement *Auth) error) (bool, error) {
	if m == nil || id == "" || epoch == 0 || check == nil || m.credentialRefreshDisabled.Load() {
		return false, errors.New("Claude reauthorization unavailable")
	}
	if tokens.AccessToken == "" || tokens.RefreshToken == "" || tokens.Expire == "" {
		return false, errors.New("Claude reauthorization requires a complete OAuth grant")
	}
	m.mu.RLock()
	guard, store := m.credentialRefreshGuard, m.store
	m.mu.RUnlock()
	if store == nil {
		return false, errors.New("Claude credential persistence unavailable")
	}
	unlock, err := m.lockRefreshContext(ctx, id)
	if err != nil {
		return false, err
	}
	defer unlock()
	if guard != nil {
		release, errGuard := guard(ctx)
		if errGuard != nil || release == nil {
			return false, errors.New("Claude credential ownership unavailable")
		}
		defer release()
	}
	ctx = context.WithValue(WithoutSkipPersist(ctx), claudeReauthorizationKey{}, true)
	_, committed, err := m.Modify(ctx, id, epoch, func(a *Auth) error {
		if !strings.EqualFold(strings.TrimSpace(a.Provider), "claude") || a.Disabled || a.Metadata == nil ||
			a.AuthKind() != AuthKindOAuth || a.AuthSourceKind() == AuthSourceMemory ||
			IsConfigAPIKeyAuth(a) || IsPluginVirtualAuth(a) {
			return errors.New("Claude reauthorization requires an existing OAuth credential")
		}
		current := a.Clone()
		a.Metadata = maps.Clone(a.Metadata)
		now := time.Now()
		a.Metadata["access_token"] = tokens.AccessToken
		a.Metadata["refresh_token"] = tokens.RefreshToken
		// Identity comes from the token exchange, never from the browser. The
		// check below must accept it before anything is published.
		a.Metadata["account_uuid"] = tokens.AccountUUID
		a.Metadata["organization_uuid"] = tokens.OrganizationUUID
		if errCheck := check(current, a); errCheck != nil {
			return errCheck
		}
		// The check accepted the identity, so only drop identity keys the
		// exchange left empty instead of writing blank values.
		for _, key := range []string{"account_uuid", "organization_uuid"} {
			if value, _ := a.Metadata[key].(string); value == "" {
				if previous, ok := current.Metadata[key]; ok {
					a.Metadata[key] = previous
				} else {
					delete(a.Metadata, key)
				}
			}
		}
		delete(a.Metadata, "refreshToken")
		a.Metadata["expired"] = tokens.Expire
		a.Metadata["last_refresh"] = now.Format(time.RFC3339)
		a.Storage = nil
		a.LastRefreshedAt = now
		a.NextRefreshAfter = time.Time{}
		a.ClearFileSnapshot()
		return nil
	})
	return committed, err
}
