package test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/registry"
	runtimeexecutor "github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor"
	_ "github.com/router-for-me/CLIProxyAPI/v8/internal/translator"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	openaihandlers "github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers/openai"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

// The Responses conversion benchmarks drive the real HTTP handler, the auth
// conductor and the provider executor end to end. Only the upstream socket is
// replaced by an in-memory transport that records the converted upstream
// request and replays a recorded-shape SSE stream, so the measured time is the
// gateway's own request and response conversion work.

const (
	perfGPTModel    = "gpt-5.5"
	perfClaudeModel = "claude-opus-5-5"
)

type perfRoute struct {
	Name     string
	Provider string
	Model    string
	Lite     bool
	Stream   func(model string) []byte
	Executor func(cfg *config.Config) cliproxyauth.ProviderExecutor
	Attrs    map[string]string
}

var perfRoutes = []perfRoute{
	{
		Name: "gpt-responses-lite", Provider: "codex", Model: perfGPTModel, Lite: true,
		Stream:   buildPerfCodexStream,
		Executor: func(cfg *config.Config) cliproxyauth.ProviderExecutor { return runtimeexecutor.NewCodexExecutor(cfg) },
		Attrs:    map[string]string{"api_key": "sk-perf-codex", "base_url": "https://upstream.invalid/backend-api/codex"},
	},
	{
		Name: "claude-responses", Provider: "claude", Model: perfClaudeModel,
		Stream:   buildPerfClaudeStream,
		Executor: func(cfg *config.Config) cliproxyauth.ProviderExecutor { return runtimeexecutor.NewClaudeExecutor(cfg) },
		Attrs:    map[string]string{"api_key": "sk-ant-api03-perf", "base_url": "https://upstream.invalid"},
	},
}

type perfUpstream struct {
	stream []byte
	mu     sync.Mutex
	body   []byte
	header http.Header
}

func (u *perfUpstream) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		var err error
		body, err = io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		_ = req.Body.Close()
	}
	u.mu.Lock()
	u.body = body
	u.header = req.Header.Clone()
	u.mu.Unlock()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(bytes.NewReader(u.stream)),
		Request:    req,
	}, nil
}

func (u *perfUpstream) RoundTripperFor(*cliproxyauth.Auth) http.RoundTripper { return u }

type perfHarness struct {
	route    perfRoute
	request  []byte
	upstream *perfUpstream
	handler  *openaihandlers.OpenAIResponsesAPIHandler
}

func newPerfHarness(tb testing.TB, route perfRoute, size perfFixtureSize) *perfHarness {
	return newPerfHarnessWithStream(tb, route, size, route.Stream(route.Model))
}

func newPerfHarnessWithStream(tb testing.TB, route perfRoute, size perfFixtureSize, stream []byte) *perfHarness {
	tb.Helper()
	gin.SetMode(gin.TestMode)
	log.SetLevel(log.WarnLevel)
	upstream := &perfUpstream{stream: stream}
	cfg := &config.Config{}
	manager := cliproxyauth.NewManager(nil, &cliproxyauth.RoundRobinSelector{}, nil)
	manager.SetRetryConfig(0, 0, 0)
	manager.SetRoundTripperProvider(upstream)
	manager.RegisterExecutor(route.Executor(cfg))
	authID := "perf-" + route.Name + "-" + size.Name
	registry.GetGlobalRegistry().RegisterClient(authID, route.Provider, []*registry.ModelInfo{{ID: route.Model}})
	tb.Cleanup(func() { registry.GetGlobalRegistry().UnregisterClient(authID) })
	attrs := map[string]string{}
	for k, v := range route.Attrs {
		attrs[k] = v
	}
	if _, err := manager.Register(context.Background(), &cliproxyauth.Auth{
		ID: authID, Provider: route.Provider, Status: cliproxyauth.StatusActive,
		Attributes: attrs, Metadata: map[string]any{"disable_cooling": true},
	}); err != nil {
		tb.Fatal(err)
	}
	base := handlers.NewBaseAPIHandlers(&cfg.SDKConfig, manager)
	return &perfHarness{
		route:    route,
		request:  buildPerfResponsesRequest(route.Model, size, route.Lite),
		upstream: upstream,
		handler:  openaihandlers.NewOpenAIResponsesAPIHandler(base),
	}
}

// do runs one full client request and returns the downstream response body.
func (h *perfHarness) do() *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(h.request))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if h.route.Lite {
		req.Header.Set("X-OpenAI-Internal-Codex-Responses-Lite", "true")
		req.Header.Set("Originator", "codex_cli_rs")
		req.Header.Set("User-Agent", "codex_cli_rs/0.160.0 (Linux 6.8; x86_64) xterm-256color")
		req.Header.Set("Session_id", "0198f2a4-4c2b-7c1e-9d3a-perf-session")
	} else {
		req.Header.Set("User-Agent", "opencode/1.2.0")
	}
	c.Request = req
	h.handler.Responses(c)
	return recorder
}

// perfNormalizeClock replaces wall-clock "created_at" values, which the
// gateway stamps from time.Now for translated streams, with zero.
func perfNormalizeClock(b []byte) []byte {
	marker := []byte(`"created_at":`)
	out := make([]byte, 0, len(b))
	for {
		i := bytes.Index(b, marker)
		if i < 0 {
			return append(out, b...)
		}
		out = append(out, b[:i+len(marker)]...)
		b = b[i+len(marker):]
		j := 0
		for j < len(b) && b[j] >= '0' && b[j] <= '9' {
			j++
		}
		if j > 0 {
			out = append(out, '0')
		}
		b = b[j:]
	}
}

func perfDigest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// perfGoldenPath stores the conversion output recorded on the baseline commit.
func perfGoldenPath(route perfRoute, size perfFixtureSize, kind string) string {
	return filepath.Join("testdata", "responses_perf", fmt.Sprintf("%s_%s.%s.sha256", route.Name, size.Name, kind))
}

// TestResponsesPerfConversionEquivalence pins the exact converted upstream
// request and downstream SSE bytes produced for the benchmark fixtures, so a
// performance change cannot alter conversion behavior. Set
// CPA_PERF_UPDATE_GOLDEN=1 to record new digests (only on a behavior baseline).
func TestResponsesPerfConversionEquivalence(t *testing.T) {
	update := os.Getenv("CPA_PERF_UPDATE_GOLDEN") == "1"
	dump := os.Getenv("CPA_PERF_DUMP_DIR")
	for _, route := range perfRoutes {
		for _, size := range perfFixtureSizes {
			t.Run(route.Name+"/"+size.Name, func(t *testing.T) {
				h := newPerfHarness(t, route, size)
				var firstUp, firstDown string
				for run := 0; run < 3; run++ {
					recorder := h.do()
					if recorder.Code != http.StatusOK {
						t.Fatalf("status %d: %s", recorder.Code, recorder.Body.String())
					}
					down := recorder.Body.Bytes()
					h.upstream.mu.Lock()
					up := append([]byte(nil), h.upstream.body...)
					h.upstream.mu.Unlock()
					if len(up) == 0 {
						t.Fatal("upstream request was not captured")
					}
					if !bytes.Contains(up, []byte(perfFinalUserSentinel)) {
						t.Fatal("converted upstream request lost the final user turn")
					}
					if !bytes.Contains(down, []byte("response.completed")) {
						t.Fatalf("downstream stream has no response.completed event: %.400s", down)
					}
					if dump != "" {
						_ = os.MkdirAll(dump, 0o755)
						_ = os.WriteFile(filepath.Join(dump, route.Name+"_"+size.Name+".client.json"), h.request, 0o644)
						_ = os.WriteFile(filepath.Join(dump, fmt.Sprintf("%s_%s.%d.upstream.json", route.Name, size.Name, run)), up, 0o644)
						_ = os.WriteFile(filepath.Join(dump, fmt.Sprintf("%s_%s.%d.downstream.sse", route.Name, size.Name, run)), down, 0o644)
					}
					upDigest, downDigest := perfDigest(up), perfDigest(perfNormalizeClock(down))
					if run == 0 {
						firstUp, firstDown = upDigest, downDigest
						t.Logf("client=%d B upstream=%d B downstream=%d B", len(h.request), len(up), len(down))
						continue
					}
					if upDigest != firstUp || downDigest != firstDown {
						t.Fatalf("conversion output is not deterministic across runs")
					}
				}
				for kind, digest := range map[string]string{"upstream": firstUp, "downstream": firstDown} {
					path := perfGoldenPath(route, size, kind)
					if update {
						if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(path, []byte(digest+"\n"), 0o644); err != nil {
							t.Fatal(err)
						}
						continue
					}
					want, err := os.ReadFile(path)
					if err != nil {
						t.Fatalf("missing golden digest %s (record it with CPA_PERF_UPDATE_GOLDEN=1 on the baseline): %v", path, err)
					}
					if strings.TrimSpace(string(want)) != digest {
						t.Fatalf("%s bytes changed: got %s want %s", kind, digest, strings.TrimSpace(string(want)))
					}
				}
			})
		}
	}
}

// BenchmarkResponsesConversionE2E measures one complete streamed /v1/responses
// request: client body parsing, request conversion, upstream request building,
// SSE parsing and response conversion back to the Responses event stream.
func BenchmarkResponsesConversionE2E(b *testing.B) {
	for _, route := range perfRoutes {
		for _, size := range perfFixtureSizes {
			b.Run(route.Name+"/"+size.Name, func(b *testing.B) {
				h := newPerfHarness(b, route, size)
				if recorder := h.do(); recorder.Code != http.StatusOK {
					b.Fatalf("status %d: %s", recorder.Code, recorder.Body.String())
				}
				b.ReportAllocs()
				b.SetBytes(int64(len(h.request) + len(h.upstream.stream)))
				b.ResetTimer()
				for b.Loop() {
					if recorder := h.do(); recorder.Code != http.StatusOK {
						b.Fatalf("status %d", recorder.Code)
					}
				}
			})
		}
	}
}

// perfMinimalStream is the shortest successful upstream stream for a route.
func perfMinimalStream(route perfRoute) []byte {
	var b strings.Builder
	if route.Provider == "codex" {
		perfSSE(&b, "response.created", o("type", "response.created", "sequence_number", 0, "response", o("id", "resp_min", "object", "response", "created_at", 1765440000, "status", "in_progress", "model", route.Model, "output", []any{})))
		perfSSE(&b, "response.output_text.delta", o("type", "response.output_text.delta", "sequence_number", 1, "item_id", "msg_min", "output_index", 0, "content_index", 0, "delta", "ok"))
		perfSSE(&b, "response.completed", o("type", "response.completed", "sequence_number", 2, "response", o("id", "resp_min", "object", "response", "created_at", 1765440000, "status", "completed", "model", route.Model, "output", []any{}, "usage", o("input_tokens", 10, "output_tokens", 1, "total_tokens", 11))))
		return []byte(b.String())
	}
	perfSSE(&b, "message_start", o("type", "message_start", "message", o("id", "msg_min", "type", "message", "role", "assistant", "model", route.Model, "content", []any{}, "stop_reason", nil, "stop_sequence", nil, "usage", o("input_tokens", 10, "output_tokens", 1))))
	perfSSE(&b, "content_block_start", o("type", "content_block_start", "index", 0, "content_block", o("type", "text", "text", "")))
	perfSSE(&b, "content_block_delta", o("type", "content_block_delta", "index", 0, "delta", o("type", "text_delta", "text", "ok")))
	perfSSE(&b, "content_block_stop", o("type", "content_block_stop", "index", 0))
	perfSSE(&b, "message_delta", o("type", "message_delta", "delta", o("stop_reason", "end_turn", "stop_sequence", nil), "usage", o("output_tokens", 1)))
	perfSSE(&b, "message_stop", o("type", "message_stop"))
	return []byte(b.String())
}

// BenchmarkResponsesConversionPhases separates the two halves of the work:
// "request" pairs the long mixed request with a minimal upstream stream and
// "stream" pairs a short request with the long upstream stream.
func BenchmarkResponsesConversionPhases(b *testing.B) {
	short := perfFixtureSize{Name: "S", Turns: 0, ImageSide: 16, PDFPages: 1, ToolOutputBytes: 256}
	for _, route := range perfRoutes {
		for _, phase := range []string{"request", "stream"} {
			b.Run(route.Name+"/"+phase, func(b *testing.B) {
				var h *perfHarness
				if phase == "request" {
					h = newPerfHarnessWithStream(b, route, perfFixtureSizes[len(perfFixtureSizes)-1], perfMinimalStream(route))
				} else {
					h = newPerfHarness(b, route, short)
				}
				if recorder := h.do(); recorder.Code != http.StatusOK {
					b.Fatalf("status %d: %s", recorder.Code, recorder.Body.String())
				}
				b.ReportAllocs()
				b.SetBytes(int64(len(h.request) + len(h.upstream.stream)))
				b.ResetTimer()
				for b.Loop() {
					if recorder := h.do(); recorder.Code != http.StatusOK {
						b.Fatalf("status %d", recorder.Code)
					}
				}
			})
		}
	}
}
