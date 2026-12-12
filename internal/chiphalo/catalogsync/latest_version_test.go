package catalogsync

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/quota"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{{"0.177.3", "0.177.1", 1}, {"0.99.0", "0.100.0", -1}, {"1.0.0", "0.999.9", 1}, {"0.177.1", "0.177.1", 0}, {"", "0.1.0", -1}, {"0.178.0-alpha.3", "0.1.0", -1}}
	for _, c := range cases {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Fatalf("CompareVersions(%q,%q)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestFetchUsesNewestOfFloorAndLatest(t *testing.T) {
	for _, tc := range []struct{ latest, want string }{{"0.180.2", "0.180.2"}, {"0.100.0", "0.170.1"}, {"", "0.170.1"}, {"garbage", "0.170.1"}} {
		f := Fetcher{ClientVersion: "0.170.1", Latest: func(_ context.Context, proxy string) string {
			if proxy != "socks5h://p:1" {
				t.Fatal("latest lookup lost the account proxy")
			}
			return tc.latest
		}, Transport: func(string) (http.RoundTripper, error) {
			return transportFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Query().Get("client_version") != tc.want || r.Header.Get("User-Agent") != "codex_cli_rs/"+tc.want {
					t.Fatalf("client_version %q, want %q", r.URL.Query().Get("client_version"), tc.want)
				}
				return response(200, `{"models":[{"slug":"gpt-6.3-astra"}]}`), nil
			}), nil
		}}
		if _, err := f.Fetch(t.Context(), quota.Credential{Token: "t", Workspace: "w", Proxy: "socks5h://p:1"}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLatestStableVersionCachesAndBacksOff(t *testing.T) {
	latestCodexVersion = latestVersionCache{}
	defer func() { latestCodexVersion = latestVersionCache{} }()
	var calls atomic.Int32
	body, status := `{"name":"@openai/codex","version":"0.177.3"}`, 200
	factory := func(string) (http.RoundTripper, error) {
		return transportFunc(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			if r.URL.String() != LatestClientVersionURL {
				t.Fatal("unexpected registry URL")
			}
			return response(status, body), nil
		}), nil
	}
	if v := LatestStableVersion(t.Context(), factory, ""); v != "0.177.3" {
		t.Fatalf("got %q", v)
	}
	if v := LatestStableVersion(t.Context(), factory, ""); v != "0.177.3" || calls.Load() != 1 {
		t.Fatal("successful lookup was not cached")
	}
	latestCodexVersion.checked = time.Now().Add(-latestVersionTTL - time.Minute)
	status = 503
	if v := LatestStableVersion(t.Context(), factory, ""); v != "0.177.3" || calls.Load() != 2 {
		t.Fatal("registry failure dropped the last known version")
	}
	if v := LatestStableVersion(t.Context(), factory, ""); v != "0.177.3" || calls.Load() != 2 {
		t.Fatal("registry failure was retried without backoff")
	}
	latestCodexVersion = latestVersionCache{}
	status, body = 200, `{"version":"0.178.0-alpha.3"}`
	if v := LatestStableVersion(t.Context(), factory, ""); v != "" {
		t.Fatal("prerelease accepted as stable")
	}
}
