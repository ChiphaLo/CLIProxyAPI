package executor

import (
	"net/http"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	coreauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	coresession "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/session"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

// openAICompatClientIdentityAttr carries openai-compatibility client-identity.
const openAICompatClientIdentityAttr = "client_identity"

func openAICompatClientIdentity(auth *coreauth.Auth) string {
	if auth == nil || auth.Attributes == nil {
		return ""
	}
	identity, _ := config.NormalizeOpenAICompatClientIdentity(auth.Attributes[openAICompatClientIdentityAttr])
	return identity
}

// applyCodexClientIdentity sends a Responses provider the client identity the
// Codex executor uses upstream. Native Codex request headers are forwarded only
// from a genuine Codex caller; User-Agent and Originator follow the Codex
// executor's precedence and cloaking rules, so both paths stay identical.
func applyCodexClientIdentity(target, client http.Header, cfg *config.Config, body []byte, sessionScope string, metadata map[string]any) {
	if target == nil {
		return
	}
	var extraUserAgents []string
	configUserAgent := ""
	if cfg != nil {
		extraUserAgents = cfg.Client.Codex.ExtraUserAgents
		configUserAgent = cfg.CodexHeaderDefaults.UserAgent
	}
	var native http.Header
	if helps.IsCodexUserAgent(client, extraUserAgents...) {
		native = client
	}
	ensureCodexClientRequestHeaders(target, native)
	deleteHeaderCaseInsensitive(target, "User-Agent")
	ensureHeaderWithConfigPrecedence(target, native, "User-Agent", configUserAgent, codexUserAgent)
	originator := ""
	if native != nil {
		originator = strings.TrimSpace(native.Get("Originator"))
	}
	if originator == "" {
		originator = codexOriginator
	}
	target.Set("Originator", originator)
	applyCodexCloakingHeaders(target, cfg, nil)
	if ojson.GetBytesNoCopy(body, "stream").Bool() {
		target.Set("Accept", "text/event-stream")
	} else {
		target.Set("Accept", "application/json")
	}
	if codexSessionHeaderValue(target) != "" {
		return
	}
	sessionID := strings.TrimSpace(ojson.GetBytesNoCopy(body, "prompt_cache_key").String())
	if sessionID == "" {
		sessionID = coresession.ForwardDerivedID(body, sdktranslator.FormatOpenAIResponse, coresession.CallerScope(sessionScope), metadata)
	}
	if sessionID != "" {
		target.Set("Session-Id", sessionID)
	}
}
