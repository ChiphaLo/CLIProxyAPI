package helps

import "testing"

func TestClaudeRequiredVersionFromError(t *testing.T) {
	msg := `{"type":"error","error":{"type":"invalid_request_error","message":"Claude Code 2.1.280 does not support this model; version 2.1.290 or newer is required. Run 'claude update', or update the Claude desktop app, then try again."}}`
	if v, ok := ClaudeRequiredVersionFromError(msg); !ok || v != "2.1.290" {
		t.Fatalf("got %q %v", v, ok)
	}
	for _, other := range []string{"version 2.1.400 or newer is required", "Overloaded", "Claude Code 2.1.280 rate limited"} {
		if _, ok := ClaudeRequiredVersionFromError(other); ok {
			t.Fatalf("unrelated error matched: %q", other)
		}
	}
}

func TestRaiseClaudeCodeVersionFloorIsMonotonicAndBounded(t *testing.T) {
	ResetClaudeCodeVersionFloorForTesting()
	defer ResetClaudeCodeVersionFloorForTesting()
	if DefaultClaudeVersion(nil) != DefaultClaudeCodeVersion {
		t.Fatal("baseline changed without an upstream requirement")
	}
	if RaiseClaudeCodeVersionFloor("2.1.200") || RaiseClaudeCodeVersionFloor("3.0.0") || RaiseClaudeCodeVersionFloor("bad") {
		t.Fatal("older, cross-major or invalid version accepted")
	}
	if !RaiseClaudeCodeVersionFloor("2.1.346") || DefaultClaudeVersion(nil) != "2.1.346" {
		t.Fatal("required version not applied")
	}
	if got := defaultClaudeDeviceProfile(nil).UserAgent; got != "claude-cli/2.1.346 (external, cli)" {
		t.Fatalf("user agent %q", got)
	}
	if !RaiseClaudeCodeVersionFloor("2.1.340") || DefaultClaudeVersion(nil) != "2.1.346" {
		t.Fatal("floor moved backwards or concurrent raise not reported")
	}
	profile := defaultClaudeDeviceProfile(nil)
	if profile.PackageVersion != defaultClaudeFingerprintPackageVersion || profile.RuntimeVersion != defaultClaudeFingerprintRuntimeVersion {
		t.Fatal("measured package/runtime fingerprint changed")
	}
}
