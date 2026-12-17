package config

import "strings"

// OpenAICompatClientIdentityCodex sends the Codex CLI client identity on the
// Responses upstream protocol.
const OpenAICompatClientIdentityCodex = "codex"

// NormalizeOpenAICompatClientIdentity maps openai-compatibility client-identity
// to its canonical value. Empty keeps the caller identity.
func NormalizeOpenAICompatClientIdentity(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", true
	case OpenAICompatClientIdentityCodex, "codex-cli", "codex-tui":
		return OpenAICompatClientIdentityCodex, true
	default:
		return "", false
	}
}
