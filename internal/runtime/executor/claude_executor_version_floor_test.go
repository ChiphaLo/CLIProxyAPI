package executor

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"context"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

const claudeVersionRequiredError = `{"type":"error","error":{"type":"invalid_request_error","message":"Claude Code 2.1.325 does not support this model; version 2.1.990 or newer is required. Run 'claude update', or update the Claude desktop app, then try again."}}`

const claudeVersionOKJSON = `{"id":"msg_01","type":"message","role":"assistant","model":"claude-opus-5","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":3,"output_tokens":1}}`

const claudeVersionOKSSE = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_01\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-opus-5\",\"content\":[],\"stop_reason\":null,\"usage\":{\"input_tokens\":3,\"output_tokens\":0}}}\n\n" +
	"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
	"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}\n\n" +
	"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
	"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\",\"stop_sequence\":null},\"usage\":{\"output_tokens\":1}}\n\n" +
	"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"

func TestClaudeExecutorRaisesVersionOnlyWhenUpstreamRequiresIt(t *testing.T) {
	for _, stream := range []bool{false, true} {
		helps.ResetClaudeCodeVersionFloorForTesting()
		var mu sync.Mutex
		var agents, billing []string
		transport := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			body, _ := io.ReadAll(req.Body)
			mu.Lock()
			agents = append(agents, req.Header.Get("User-Agent"))
			if i := bytes.Index(body, []byte("cc_version=")); i >= 0 {
				billing = append(billing, string(body[i:i+20]))
			}
			attempt := len(agents)
			mu.Unlock()
			if attempt == 1 {
				return &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(claudeVersionRequiredError)), Request: req}, nil
			}
			if stream {
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(claudeVersionOKSSE)), Request: req}, nil
			}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(claudeVersionOKJSON)), Request: req}, nil
		})
		ctx := context.WithValue(t.Context(), "cliproxy.roundtripper", http.RoundTripper(transport))
		auth := &cliproxyauth.Auth{ID: "version-floor-test", Metadata: claudeOAuthTestMetadata(), Attributes: map[string]string{"api_key": "sk-ant-oat-version-floor", "cloak_mode": "always"}}
		request := cliproxyexecutor.Request{Model: "claude-opus-5", Payload: []byte(`{"model":"claude-opus-5","max_tokens":16,"messages":[{"role":"user","content":"reply OK"}]}`)}
		options := cliproxyexecutor.Options{Stream: stream, SourceFormat: sdktranslator.FormatClaude, ResponseFormat: sdktranslator.FormatClaude}
		executor := NewClaudeExecutor(&config.Config{})
		if stream {
			result, err := executor.ExecuteStream(ctx, auth, request, options)
			if err != nil {
				t.Fatalf("stream retry failed: %v", err)
			}
			for chunk := range result.Chunks {
				if chunk.Err != nil {
					t.Fatalf("stream chunk error: %v", chunk.Err)
				}
			}
		} else if _, err := executor.Execute(ctx, auth, request, options); err != nil {
			t.Fatalf("retry failed: %v", err)
		}
		if len(agents) != 2 || !strings.HasPrefix(agents[0], "claude-cli/"+helps.DefaultClaudeCodeVersion+" ") || !strings.HasPrefix(agents[1], "claude-cli/2.1.990 ") {
			t.Fatalf("stream=%v user agents = %q", stream, agents)
		}
		if len(billing) == 2 && (!strings.HasPrefix(billing[0], "cc_version="+helps.DefaultClaudeCodeVersion) || !strings.HasPrefix(billing[1], "cc_version=2.1.990")) {
			t.Fatalf("stream=%v billing versions = %q", stream, billing)
		}
	}
	helps.ResetClaudeCodeVersionFloorForTesting()
}

func TestClaudeExecutorDoesNotRetryUnrelatedErrors(t *testing.T) {
	helps.ResetClaudeCodeVersionFloorForTesting()
	attempts := 0
	transport := roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		attempts++
		return &http.Response{StatusCode: http.StatusBadRequest, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"type":"error","error":{"type":"invalid_request_error","message":"bad request"}}`)), Request: req}, nil
	})
	ctx := context.WithValue(t.Context(), "cliproxy.roundtripper", http.RoundTripper(transport))
	auth := &cliproxyauth.Auth{ID: "version-floor-test", Metadata: claudeOAuthTestMetadata(), Attributes: map[string]string{"api_key": "sk-ant-oat-version-floor", "cloak_mode": "always"}}
	request := cliproxyexecutor.Request{Model: "claude-opus-5", Payload: []byte(`{"model":"claude-opus-5","max_tokens":16,"messages":[{"role":"user","content":"reply OK"}]}`)}
	if _, err := NewClaudeExecutor(&config.Config{}).Execute(ctx, auth, request, cliproxyexecutor.Options{SourceFormat: sdktranslator.FormatClaude, ResponseFormat: sdktranslator.FormatClaude}); err == nil || attempts != 1 || helps.ClaudeCodeVersionFloor() != "" {
		t.Fatalf("unrelated error retried or raised version: attempts=%d", attempts)
	}
}
