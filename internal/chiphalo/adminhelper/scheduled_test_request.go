package adminhelper

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/clientkeys"
)

const scheduledTestOp = "run_scheduled_test"

// ScheduledTestBudgetLimited is a valid inference response that stopped at a
// generation limit before the probe could confirm a complete answer.
const ScheduledTestBudgetLimited = "budget_limited"

// EnableScheduledTests installs an inference client pinned to the local gateway.
// The GUI cannot supply credentials, origins, paths, or arbitrary request bodies.
func (s *Service) EnableScheduledTests(origin, env string) error {
	backend, err := NewHTTPBackend(origin, env)
	if err != nil {
		return err
	}
	s.testBackend = backend
	return nil
}

func ValidTestModel(model string) bool {
	return model != "" && len(model) <= 256 && strings.IndexFunc(model, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) == -1
}

func (s *Service) scheduledTest(ctx context.Context, payload map[string]json.RawMessage) Result {
	var model string
	if len(payload) != 1 || json.Unmarshal(payload["model"], &model) != nil || !ValidTestModel(model) {
		return failure("invalid test model")
	}
	if s.testBackend == nil {
		return failure("scheduled inference is not enabled")
	}
	select {
	case s.testSlots <- struct{}{}:
		defer func() { <-s.testSlots }()
	default:
		return failure("scheduled inference busy")
	}

	return s.testBackend.runScheduledTest(ctx, model)
}

func (b *HTTPBackend) runScheduledTest(ctx context.Context, model string) Result {
	ids, err := b.Catalog(ctx)
	if err != nil {
		return failure("gateway catalog unavailable")
	}
	found := false
	for _, id := range ids {
		if id == model {
			found = true
			break
		}
	}
	if !found {
		return failure("model is no longer in the gateway catalog")
	}
	key, err := clientkeys.ReadLegacyAdminKey(b.env)
	if err != nil {
		return failure("gateway authentication unavailable")
	}
	bodyDoc := ojson.NewDocString(`{"input":"test message","stream":false,"max_output_tokens":64}`)
	if err := bodyDoc.Set("model", model); err != nil {
		return failure("cannot build scheduled request")
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, b.origin+"/v1/responses", bytes.NewReader(bodyDoc.Bytes()))
	if err != nil {
		return failure("cannot build scheduled request")
	}
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json")
	r.Header.Set("User-Agent", "CPA-Scheduled-Test/1")
	start := time.Now()
	resp, err := b.client.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return failure("scheduled request timed out or was interrupted")
		}
		return failure("gateway request failed")
	}
	defer func() { _ = resp.Body.Close() }()
	result := func(message string) Result {
		out := Result{"ok": message == "", "http_status": resp.StatusCode, "duration_ms": time.Since(start).Milliseconds()}
		if message != "" {
			out["error"] = message
		}
		return out
	}
	if resp.StatusCode != http.StatusOK {
		return result("gateway returned HTTP " + strconv.Itoa(resp.StatusCode))
	}
	const limit = 256 * 1024
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	var response struct {
		ID                string          `json:"id"`
		Status            string          `json:"status"`
		Error             json.RawMessage `json:"error"`
		IncompleteDetails struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
	}
	if err != nil || len(body) > limit || json.Unmarshal(body, &response) != nil || response.ID == "" || len(response.Error) > 0 && string(response.Error) != "null" {
		return result("invalid Responses result")
	}
	if response.Status == "incomplete" {
		switch response.IncompleteDetails.Reason {
		case "max_output_tokens":
			out := result("")
			out["ok"] = false
			out["outcome"] = ScheduledTestBudgetLimited
			return out
		case "content_filter":
			return result("Responses request stopped by content filter")
		}
	}
	if response.Status != "completed" {
		return result("Responses request did not complete")
	}
	return result("")
}
