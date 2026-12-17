package executor

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	coreexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

func TestNativeResponsesCodexClientIdentity(t *testing.T) {
	nativeUA := "codex-tui/0.178.0 (Windows 10.0.26100; x86_64) (codex-tui; 0.178.0)"
	for _, tc := range []struct {
		name        string
		identity    string
		client      http.Header
		cloakingOff bool
		wantUA      string
		wantOrig    string
		wantSession string
		wantVersion string
	}{
		{name: "off keeps caller", identity: "", client: http.Header{"User-Agent": {"OpenAI/Python"}}, wantUA: "", wantOrig: "", wantSession: ""},
		{name: "generic caller", identity: "codex", client: http.Header{"User-Agent": {"OpenAI/Python"}, "Version": {"9.9.9"}}, wantUA: codexUserAgent, wantOrig: codexOriginator, wantSession: "cache-fixture"},
		{name: "native caller cloaked", identity: "codex", client: http.Header{"User-Agent": {nativeUA}, "Originator": {"codex-tui"}, "Version": {"0.178.0"}, "Session-Id": {"sess-native"}}, wantUA: codexUserAgent, wantOrig: codexOriginator, wantSession: "sess-native", wantVersion: "0.178.0"},
		{name: "native caller uncloaked", identity: "codex", cloakingOff: true, client: http.Header{"User-Agent": {nativeUA}, "Originator": {"codex_vscode"}, "Session-Id": {"sess-native"}}, wantUA: nativeUA, wantOrig: "codex_vscode", wantSession: "sess-native"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := make(chan http.Header, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got <- r.Header.Clone()
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"id":"resp_identity","object":"response","model":"gpt-fixture","status":"completed","output":[{"type":"message","id":"msg_identity","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok","annotations":[]}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
			}))
			defer server.Close()
			cfg := &config.Config{}
			cfg.Codex.DisableCodexCloaking = tc.cloakingOff
			e := NewOpenAICompatExecutor("fixture", cfg)
			attrs := map[string]string{"base_url": server.URL, "api_key": "fixture-key", "upstream_protocol": "responses"}
			if tc.identity != "" {
				attrs["client_identity"] = tc.identity
			}
			auth := &coreauth.Auth{ID: "identity-fixture", Attributes: attrs}
			req := coreexecutor.Request{Model: "gpt-fixture", Payload: []byte(`{"model":"gpt-fixture","prompt_cache_key":"cache-fixture","input":"hi"}`)}
			opts := coreexecutor.Options{SourceFormat: sdktranslator.FormatOpenAIResponse, Headers: tc.client}
			if _, err := e.Execute(context.Background(), auth, req, opts); err != nil {
				t.Fatal(err)
			}
			h := <-got
			if tc.wantUA != "" && h.Get("User-Agent") != tc.wantUA {
				t.Fatalf("User-Agent = %q, want %q", h.Get("User-Agent"), tc.wantUA)
			}
			if tc.identity == "" && h.Get("User-Agent") == codexUserAgent {
				t.Fatal("identity applied while disabled")
			}
			if h.Get("Originator") != tc.wantOrig {
				t.Fatalf("Originator = %q, want %q", h.Get("Originator"), tc.wantOrig)
			}
			if codexSessionHeaderValue(h) != tc.wantSession {
				t.Fatalf("session = %q, want %q", codexSessionHeaderValue(h), tc.wantSession)
			}
			if h.Get("Version") != tc.wantVersion {
				t.Fatalf("Version = %q, want %q", h.Get("Version"), tc.wantVersion)
			}
		})
	}
}
