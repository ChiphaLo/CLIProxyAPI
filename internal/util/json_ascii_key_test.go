package util

import "testing"

func TestMayContainLowercaseJSONMarker(t *testing.T) {
	const marker = `"service_tier"`
	for _, tc := range []struct {
		body string
		want bool
	}{
		{`{"service_tier":"priority"}`, true},
		{`{"\u0073ervice_tier":"priority"}`, true},
		{`{"service\u005Ftier":"priority"}`, true},
		{`{"service_ti\u0065r":"priority"}`, true},
		{`{"text":"\u003c\u003E\u0026\u4e2d"}`, false},
		{`{"text":"quote\\n","service-tier":"priority"}`, false},
	} {
		if got := MayContainLowercaseJSONMarker([]byte(tc.body), marker); got != tc.want {
			t.Errorf("byte filter for %s = %v, want %v", tc.body, got, tc.want)
		}
		if got := MayContainLowercaseJSONMarkerString(tc.body, marker); got != tc.want {
			t.Errorf("string filter for %s = %v, want %v", tc.body, got, tc.want)
		}
	}
}
