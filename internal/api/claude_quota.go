package api

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/quota"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
)

// Only explicitly enabled isolated cores register this route. OAuth material
// stays in the live native auth manager, including refresh ownership.
func (s *Server) claudeQuotaHandler() gin.HandlerFunc {
	var mu sync.Mutex
	var cache claudeQuotaCache
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		mu.Lock()
		defer mu.Unlock()
		var selected *auth.Auth
		for _, a := range s.handlers.AuthManager.List() {
			if a.Provider != "claude" || a.Disabled {
				continue
			}
			if token, _ := a.Metadata["access_token"].(string); token == "" {
				continue
			}
			if selected != nil {
				c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Claude account mapping is ambiguous"})
				return
			}
			selected = a
		}
		if selected == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Claude OAuth account unavailable"})
			return
		}
		identity, _ := selected.Metadata["account_uuid"].(string)
		if identity == "" {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Claude account identity unavailable"})
			return
		}
		h := sha256.Sum256([]byte(identity))
		id := fmt.Sprintf("claude_%x", h[:12])
		now := time.Now().Unix()
		if cache.id != id {
			cache = claudeQuotaCache{id: id}
		}
		if now < cache.next {
			cache.reply(c, now)
			return
		}
		proxy := selected.ProxyURL
		if proxy == "" {
			proxy = s.cfg.ProxyURL
		}
		token, _ := selected.Metadata["access_token"].(string)
		ctx, cancel := context.WithTimeout(c.Request.Context(), 6*time.Second)
		defer cancel()
		value, err := (quota.Fetcher{}).FetchClaude(ctx, token, proxy, id, now)
		cache.record(value, err, time.Now().Unix())
		cache.reply(c, time.Now().Unix())
	}
}

// The handler serializes reads and refreshes. Never roll a cached window
// forward or share it with a different OAuth identity.
type claudeQuotaCache struct {
	id              string
	last            quota.ClaudeSnapshot
	next            int64
	failed, limited bool
}

func (q *claudeQuotaCache) record(v quota.ClaudeSnapshot, err error, now int64) {
	q.failed, q.limited = err != nil, false
	if err != nil {
		q.next = now + 60
		var limit *quota.ClaudeRateLimit
		if errors.As(err, &limit) {
			q.next, q.limited = limit.RetryAt(now), true
		}
		return
	}
	q.last, q.next = v, now+300
	for _, w := range []*quota.ClaudeWindow{v.FiveHour, v.Weekly} {
		if w != nil {
			q.next = min(q.next, w.Reset)
		}
	}
}

func (q *claudeQuotaCache) reply(c *gin.Context, now int64) {
	v := q.last
	if v.FiveHour != nil && v.FiveHour.Reset <= now {
		v.FiveHour = nil
	}
	if v.Weekly != nil && v.Weekly.Reset <= now {
		v.Weekly = nil
	}
	if q.failed && (v.ID != q.id || now-v.Updated >= 3600 || (v.FiveHour == nil && v.Weekly == nil)) {
		if q.limited {
			c.JSON(http.StatusTooManyRequests, gin.H{"error": "Claude quota rate limited"})
		} else {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "Claude official quota unavailable"})
		}
		return
	}
	v.Stale, v.RateLimited = q.failed, q.limited
	c.JSON(200, v)
}
