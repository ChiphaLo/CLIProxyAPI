package helps

import (
	"strconv"
	"strings"
	"sync"

	"github.com/MoeForge/moego/regexp"
)

// Anthropic rejects models that need a newer Claude Code release with
// "Claude Code X does not support this model; version Y or newer is required".
// The emulated software profile stays pinned to the measured baseline and only
// advances to the exact version the upstream demands, never to an unrequested
// newer release.
var claudeRequiredVersionPattern = regexp.MustCompile(`(?i)claude code[^;]{0,64}does not support this model;?\s*version\s+(\d{1,3})\.(\d{1,3})\.(\d{1,4})\s+or newer is required`)

var claudeCodeVersionFloor struct {
	mu      sync.RWMutex
	version claudeCLIVersion
	set     bool
}

// ClaudeCodeVersionFloor returns the upstream-required version learned in this
// process, or "" while the measured baseline is still accepted.
func ClaudeCodeVersionFloor() string {
	claudeCodeVersionFloor.mu.RLock()
	defer claudeCodeVersionFloor.mu.RUnlock()
	if !claudeCodeVersionFloor.set {
		return ""
	}
	v := claudeCodeVersionFloor.version
	return strconv.Itoa(v.major) + "." + strconv.Itoa(v.minor) + "." + strconv.Itoa(v.patch)
}

// ClaudeRequiredVersionFromError extracts the minimum Claude Code version an
// upstream error demands.
func ClaudeRequiredVersionFromError(message string) (string, bool) {
	if !strings.Contains(strings.ToLower(message), "or newer is required") {
		return "", false
	}
	m := claudeRequiredVersionPattern.FindStringSubmatch(message)
	if len(m) != 4 {
		return "", false
	}
	return m[1] + "." + m[2] + "." + m[3], true
}

// RaiseClaudeCodeVersionFloor advances the emulated Claude Code version to the
// upstream-required one. It is monotonic and keeps the baseline major version.
// It reports whether the effective version now satisfies the requirement, which
// also covers a concurrent request that already raised it, so the caller
// retries once.
func RaiseClaudeCodeVersionFloor(required string) bool {
	next, ok := parseClaudeSemver(required)
	if !ok {
		return false
	}
	base, _ := parseClaudeSemver(DefaultClaudeCodeVersion)
	if next.major != base.major || next.Compare(base) <= 0 {
		return false
	}
	claudeCodeVersionFloor.mu.Lock()
	defer claudeCodeVersionFloor.mu.Unlock()
	if claudeCodeVersionFloor.set && next.Compare(claudeCodeVersionFloor.version) <= 0 {
		return true
	}
	claudeCodeVersionFloor.version, claudeCodeVersionFloor.set = next, true
	ResetClaudeDeviceProfileCache()
	return true
}

// ResetClaudeCodeVersionFloorForTesting restores the measured baseline.
func ResetClaudeCodeVersionFloorForTesting() {
	claudeCodeVersionFloor.mu.Lock()
	claudeCodeVersionFloor.version, claudeCodeVersionFloor.set = claudeCLIVersion{}, false
	claudeCodeVersionFloor.mu.Unlock()
}

func defaultClaudeUserAgent() string {
	if floor := ClaudeCodeVersionFloor(); floor != "" {
		return "claude-cli/" + floor + " (external, cli)"
	}
	return defaultClaudeFingerprintUserAgent
}
