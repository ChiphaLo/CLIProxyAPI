package adminhelper

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/MoeForge/moego/json"
)

const codexReauthorizationOp = "codex_reauthorization"

func (s *Service) codexReauthorization(ctx context.Context, payload map[string]json.RawMessage) Result {
	if s.inventory == nil || !s.inventory.private || allowed(payload, "account_id", "action", "callback_url") != nil {
		return failure("codex_login_unavailable")
	}
	var id, action, callback string
	if json.Unmarshal(payload["account_id"], &id) != nil || id == "" || len(id) > 256 ||
		json.Unmarshal(payload["action"], &action) != nil {
		return failure("invalid_codex_login")
	}
	switch action {
	case "start":
		if len(payload) != 2 {
			return failure("invalid_codex_login")
		}
	case "complete":
		if json.Unmarshal(payload["callback_url"], &callback) != nil || callback == "" || len(callback) > 8192 {
			return failure("invalid_codex_callback")
		}
	default:
		return failure("invalid_codex_login")
	}
	b, _ := json.Marshal(map[string]string{"account_id": id, "action": action, "callback_url": callback})
	value, err := s.inventory.postCodexReauthorization(ctx, b)
	if err != nil {
		return failure("codex_login_unavailable")
	}
	return value
}

func (b *HTTPBackend) postCodexReauthorization(ctx context.Context, body []byte) (Result, error) {
	unavailable := errors.New("Codex reauthorization control unavailable")
	if !b.private {
		return nil, unavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.origin+"/codex-reauthorization", bytes.NewReader(body))
	if err != nil {
		return nil, unavailable
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, unavailable
	}
	defer func() { _ = resp.Body.Close() }()
	var value Result
	const max = 8192
	raw, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil || resp.StatusCode != http.StatusOK || len(raw) > max || json.Unmarshal(raw, &value) != nil {
		return nil, unavailable
	}
	return value, nil
}
