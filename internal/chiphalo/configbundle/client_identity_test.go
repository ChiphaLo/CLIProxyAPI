package configbundle

import (
	"context"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
)

func TestProviderClientIdentityFollowsProtocol(t *testing.T) {
	in := fixture()
	in.State = []byte(strings.Replace(string(in.State), `"id":"provider"`, `"id":"provider","upstreamProtocol":"responses","clientIdentity":true`, 1))
	out, err := Build(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.ParseConfigBytes(out.Config)
	if err != nil || cfg.OpenAICompatibility[0].ClientIdentity != config.OpenAICompatClientIdentityCodex {
		t.Fatalf("Responses provider lost Codex identity: %v", err)
	}
	seed, err := Inventory(out.Config, out.Context, []byte(`{"models":[]}`))
	if err != nil || seed["providers"].([]provider)[0].ClientIdentity == nil || !*seed["providers"].([]provider)[0].ClientIdentity {
		t.Fatalf("inventory lost Codex identity: %v", err)
	}
	// A draft without the field keeps the published identity.
	in.Config, in.Generated, in.Context = out.Config, out.Generated, out.Context
	in.State = []byte(strings.Replace(string(in.State), `,"clientIdentity":true`, "", 1))
	out, err = Build(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if cfg, _ = config.ParseConfigBytes(out.Config); cfg.OpenAICompatibility[0].ClientIdentity != config.OpenAICompatClientIdentityCodex {
		t.Fatal("re-apply dropped Codex identity")
	}
	// Switching to Chat Completions removes it.
	in.Config, in.Generated, in.Context = out.Config, out.Generated, out.Context
	in.State = []byte(strings.Replace(string(in.State), `"upstreamProtocol":"responses"`, `"upstreamProtocol":"chat"`, 1))
	out, err = Build(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if cfg, _ = config.ParseConfigBytes(out.Config); cfg.OpenAICompatibility[0].ClientIdentity != "" {
		t.Fatal("Chat Completions provider kept Codex identity")
	}
}

func TestNativeClaudeClientIdentityTogglesClaudeCodeProfile(t *testing.T) {
	for _, modern := range []bool{false, true} {
		in := nativeFixture()
		if modern {
			in.Config = []byte("access: {api-keys: [fixture]}\napi-keys: {openai-compatibility: [], claude: []}\n")
		}
		in.State = []byte(strings.Replace(string(in.State), `"upstreamProtocol":"messages"`, `"upstreamProtocol":"messages","clientIdentity":true`, 1))
		out, err := Build(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := config.ParseConfigBytes(out.Config)
		if err != nil || len(cfg.ClaudeKey) != 1 || cfg.ClaudeKey[0].FingerprintProfile != config.ClaudeFingerprintProfileClaudeCodeCLI {
			t.Fatalf("modern=%v: Claude Code profile not enabled: %v", modern, err)
		}
		in.Config, in.Generated, in.Context = out.Config, out.Generated, out.Context
		in.State = []byte(strings.Replace(string(in.State), `"clientIdentity":true`, `"clientIdentity":false`, 1))
		out, err = Build(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if cfg, _ = config.ParseConfigBytes(out.Config); cfg.ClaudeKey[0].FingerprintProfile != "" {
			t.Fatalf("modern=%v: Claude Code profile not removed", modern)
		}
	}
}
