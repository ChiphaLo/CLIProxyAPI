package catalogsync

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/quota"
)

// LatestClientVersionURL is the npm stable dist-tag manifest of the Codex CLI.
// The official catalog gates models by client_version, so discovery follows the
// newest stable release instead of a version pinned at build time.
const LatestClientVersionURL = "https://registry.npmjs.org/@openai/codex/latest"

const (
	latestVersionTTL     = 6 * time.Hour
	latestVersionRetry   = 30 * time.Minute
	latestVersionTimeout = 8 * time.Second
)

type latestVersionCache struct {
	mu      sync.Mutex
	value   string
	checked time.Time
	ok      bool
}

var latestCodexVersion latestVersionCache

// CompareVersions orders two x.y.z versions; invalid input sorts lowest.
func CompareVersions(a, b string) int {
	pa, okA := parseVersion(a)
	pb, okB := parseVersion(b)
	switch {
	case !okA && !okB:
		return 0
	case !okA:
		return -1
	case !okB:
		return 1
	}
	for i := range pa {
		if pa[i] != pb[i] {
			if pa[i] > pb[i] {
				return 1
			}
			return -1
		}
	}
	return 0
}

func parseVersion(value string) ([3]int, bool) {
	var out [3]int
	if !versionPattern.MatchString(value) {
		return out, false
	}
	for i, part := range strings.Split(value, ".") {
		n, err := strconv.Atoi(part)
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// LatestStableVersion returns the cached newest stable Codex CLI version, or ""
// when the registry is unreachable. Lookups are bounded, cached and never block
// catalog discovery beyond latestVersionTimeout.
func LatestStableVersion(ctx context.Context, factory quota.TransportFactory, proxy string) string {
	c := &latestCodexVersion
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	ttl := latestVersionRetry
	if c.ok {
		ttl = latestVersionTTL
	}
	if !c.checked.IsZero() && now.Sub(c.checked) < ttl {
		return c.value
	}
	if version := fetchLatestVersion(ctx, factory, proxy); version != "" {
		c.value, c.ok = version, true
	} else {
		c.ok = false
	}
	c.checked = now
	return c.value
}

func fetchLatestVersion(parent context.Context, factory quota.TransportFactory, proxy string) string {
	if factory == nil {
		factory = quota.OfficialTransport
	}
	transport, err := factory(proxy)
	if err != nil {
		return ""
	}
	if idle, ok := transport.(interface{ CloseIdleConnections() }); ok {
		defer idle.CloseIdleConnections()
	}
	ctx, cancel := context.WithTimeout(parent, latestVersionTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, LatestClientVersionURL, nil)
	if err != nil {
		return ""
	}
	request.Header.Set("Accept", "application/json")
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return ""
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return ""
	}
	var manifest struct {
		Version string `json:"version"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&manifest) != nil || !versionPattern.MatchString(manifest.Version) {
		return ""
	}
	return manifest.Version
}
