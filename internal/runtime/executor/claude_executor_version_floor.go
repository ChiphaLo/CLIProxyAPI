package executor

import (
	"context"

	"github.com/router-for-me/CLIProxyAPI/v8/internal/runtime/executor/helps"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/auth"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
	log "github.com/sirupsen/logrus"
)

func (e *ClaudeExecutor) Execute(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (cliproxyexecutor.Response, error) {
	resp, err := e.executeOnce(ctx, auth, req, opts)
	if err != nil && e.raiseClaudeCodeVersionFrom(ctx, err) {
		return e.executeOnce(ctx, auth, req, opts)
	}
	return resp, err
}

func (e *ClaudeExecutor) ExecuteStream(ctx context.Context, auth *cliproxyauth.Auth, req cliproxyexecutor.Request, opts cliproxyexecutor.Options) (*cliproxyexecutor.StreamResult, error) {
	result, err := e.executeStreamOnce(ctx, auth, req, opts)
	if err != nil && e.raiseClaudeCodeVersionFrom(ctx, err) {
		return e.executeStreamOnce(ctx, auth, req, opts)
	}
	return result, err
}

// raiseClaudeCodeVersionFrom advances the emulated Claude Code version only when
// Anthropic names the minimum it requires, and only for the built-in profile;
// an operator-pinned claude-header-defaults.user-agent is never overridden.
func (e *ClaudeExecutor) raiseClaudeCodeVersionFrom(ctx context.Context, err error) bool {
	if ctx.Err() != nil || (e.cfg != nil && e.cfg.ClaudeHeaderDefaults.UserAgent != "") {
		return false
	}
	required, ok := helps.ClaudeRequiredVersionFromError(err.Error())
	if !ok || !helps.RaiseClaudeCodeVersionFloor(required) {
		return false
	}
	log.Infof("claude: upstream requires Claude Code %s; emulated version raised and request retried once", required)
	return true
}
