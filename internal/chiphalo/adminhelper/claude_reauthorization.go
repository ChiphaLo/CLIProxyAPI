package adminhelper

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/privatefile"
)

const claudeReauthorizationOp = "claude_reauthorization"

// claudeReauthorizationOrigin is the fixed isolated Claude core. Like the
// quota lookup, the GUI supplies no origin, credential, header or account.
var claudeReauthorizationOrigin = "http://127.0.0.1:8334/v1/claude/reauthorization"

func (s *Service) claudeReauthorization(ctx context.Context, payload map[string]json.RawMessage) Result {
	if allowed(payload, "action", "callback_url") != nil {
		return failure("invalid_claude_login")
	}
	var action, callback string
	if json.Unmarshal(payload["action"], &action) != nil {
		return failure("invalid_claude_login")
	}
	switch action {
	case "start":
		if len(payload) != 1 {
			return failure("invalid_claude_login")
		}
	case "complete":
		if json.Unmarshal(payload["callback_url"], &callback) != nil || callback == "" || len(callback) > 8192 {
			return failure("invalid_claude_callback")
		}
	default:
		return failure("invalid_claude_login")
	}
	raw, err := privatefile.Read(s.paths.Vault, 2*1024*1024, true)
	if err != nil {
		return failure("claude_login_unavailable")
	}
	doc, err := object(raw)
	var key string
	if err != nil || json.Unmarshal(doc["claude_native"], &key) != nil || key == "" {
		return failure("claude_login_unavailable")
	}
	body := map[string]string{"action": action}
	if action == "complete" {
		body["callback_url"] = callback
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return failure("invalid_claude_login")
	}
	// The core's own token exchange is bounded below this deadline.
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, claudeReauthorizationOrigin, bytes.NewReader(encoded))
	if err != nil {
		return failure("claude_login_unavailable")
	}
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Content-Type", "application/json")
	t := &http.Transport{Proxy: nil}
	defer t.CloseIdleConnections()
	client := &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := client.Do(request)
	if err != nil {
		return failure("claude_login_unavailable")
	}
	defer func() { _ = r.Body.Close() }()
	const max = 8192
	reply, err := io.ReadAll(io.LimitReader(r.Body, max+1))
	if err != nil || r.StatusCode != http.StatusOK || len(reply) > max {
		return failure("claude_login_unavailable")
	}
	var value struct {
		OK        bool   `json:"ok"`
		Error     string `json:"error"`
		URL       string `json:"url"`
		ExpiresIn int    `json:"expires_in"`
	}
	if json.Unmarshal(reply, &value) != nil {
		return failure("claude_login_unavailable")
	}
	if !value.OK {
		if value.Error == "" || len(value.Error) > 64 || !identity.MatchString(value.Error) {
			return failure("claude_login_unavailable")
		}
		return failure(value.Error)
	}
	if action == "start" {
		if value.URL == "" || len(value.URL) > 4096 || value.ExpiresIn <= 0 {
			return failure("claude_login_unavailable")
		}
		return Result{"ok": true, "url": value.URL, "expires_in": value.ExpiresIn}
	}
	return Result{"ok": true}
}
