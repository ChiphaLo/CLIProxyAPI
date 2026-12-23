// Package gateway adapts the deployed CPA contracts to the upstream Go runtime.
// Protocol translation is owned by upstream; this package is admission and audit.
package gateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/compat"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/nativegemini"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/chiphalo/opencode"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
	cliproxysession "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/session"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/usage"
)

const MaxBodyBytes int64 = 64 * 1024 * 1024

type requestMetadata struct {
	Model, KeyID, IP, Path string
	Started                time.Time
	AccountAuthID          string
	Account                AccountBinding
}
type metadataKey struct{}

// Admission must be installed with api.WithProxyMiddleware, after authentication.
// keyID maps an authenticated principal to a public key identifier, not a secret.
func Admission(keyID func(string) string) gin.HandlerFunc {
	return AdmissionWithOptions(AdmissionOptions{KeyID: keyID})
}

type AdmissionOptions struct {
	KeyID             func(string) string
	Authorize         func(keyID, model string) error
	Resolve           func(model, path string) (routedModel, authID string, err error)
	Decorate          func(context.Context, string) context.Context
	SnapshotDecorator func() func(context.Context, string) context.Context
	Continuations     *ConversationStore
	ChargeTurn        func(keyID string) bool
	websocketSlots    chan struct{}
}

func AdmissionWithOptions(options AdmissionOptions) gin.HandlerFunc {
	if options.Continuations == nil {
		options.Continuations = NewConversationStore()
	}
	if options.websocketSlots == nil {
		options.websocketSlots = make(chan struct{}, 8)
	}
	return func(c *gin.Context) {
		c.Request.Header.Del(cliproxysession.BridgeHeader)
		if websocketAdmission(c, options) {
			return
		}
		urlModel, nativeAction, native := nativegemini.Parse(c.Request.Method, c.Request.URL.Path)
		responses := strings.HasSuffix(c.Request.URL.Path, "/responses")
		if c.Request.Method != http.MethodPost || (!native && !responses && !strings.HasSuffix(c.Request.URL.Path, "/chat/completions")) {
			c.Next()
			return
		}
		started := time.Now()
		if c.Request.ContentLength > MaxBodyBytes {
			abort(c, http.StatusRequestEntityTooLarge, "request body exceeds 64 MiB")
			return
		}
		reader := http.MaxBytesReader(c.Writer, c.Request.Body, MaxBodyBytes)
		var body []byte
		var err error
		if c.Request.ContentLength > 0 {
			var buffer bytes.Buffer
			buffer.Grow(int(c.Request.ContentLength) + bytes.MinRead)
			_, err = buffer.ReadFrom(reader)
			body = buffer.Bytes()
		} else {
			body, err = io.ReadAll(reader)
		}
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				abort(c, http.StatusRequestEntityTooLarge, "request body exceeds 64 MiB")
			} else {
				abort(c, http.StatusBadRequest, "cannot read request body")
			}
			return
		}
		if !ojson.ValidBytes(body) || !util.ParseGJSONBytesNoCopy(body).IsObject() {
			abort(c, http.StatusBadRequest, "request body must be a JSON object")
			return
		}
		model := urlModel
		var fields responseAdmissionFields
		var inspectedBody []byte
		if native {
			err = validateGeminiBody(body, urlModel, nativeAction)
		} else if responses {
			fields = inspectResponseAdmission(body)
			model, err = checkedRequestModel(fields.model, fields.ambiguousModel)
			inspectedBody = body
		} else {
			model, err = requestModel(body)
		}
		if err != nil {
			abort(c, http.StatusBadRequest, "request requires one unambiguous string model")
			return
		}
		if responses && (native || strings.HasPrefix(model, "opencode/")) {
			body, err = compat.NormalizeOpenCodeTools(body)
			if err != nil {
				// Errors contain schema metadata, never the request text or credentials.
				abort(c, http.StatusBadRequest, err.Error())
				return
			}
		}
		publicKeyID := ""
		if options.KeyID != nil {
			publicKeyID = options.KeyID(c.GetString("userApiKey"))
		}
		if publicKeyID == "" {
			abort(c, http.StatusForbidden, "authenticated key has no CPA audit identity")
			return
		}
		if options.Authorize != nil && options.Authorize(publicKeyID, model) != nil {
			abort(c, http.StatusForbidden, "model is not permitted for this CPA key")
			return
		}
		pinnedAuthID := ""
		if options.Resolve != nil {
			routed, authID, err := options.Resolve(model, c.Request.URL.Path)
			if err != nil {
				abort(c, http.StatusBadRequest, err.Error())
				return
			}
			pinnedAuthID = authID
			if routed != model {
				if native {
					abort(c, http.StatusBadRequest, "native Gemini model routing must preserve the URL resource")
					return
				}
				body, err = ojson.SetBytes(body, "model", routed)
				if err != nil {
					abort(c, http.StatusBadRequest, "cannot resolve CPA model route")
					return
				}
			}
		}
		metadata := requestMetadata{
			Model: model, KeyID: publicKeyID, IP: c.ClientIP(), Path: c.Request.URL.Path, Started: started,
		}
		registeredAuthID := pinnedAuthID
		var continuation *continuationWriter
		credentialHash := sha256.Sum256([]byte(c.Request.Header.Get("Authorization")))
		conversationID := conversationKey{Key: publicKeyID + ":" + hex.EncodeToString(credentialHash[:]), Model: model, Path: c.Request.URL.Path}
		if responses {
			if len(body) != 0 && len(body) == len(inspectedBody) && &body[0] == &inspectedBody[0] {
				// Duplicate-field rejection retains its original timing/status.
				// Any rewrite invalidates these offsets and must re-index.
				if fields.duplicate {
					err = errors.New("duplicate request field")
				} else {
					body, pinnedAuthID, err = options.Continuations.prepareWithPrevious(body, conversationID, pinnedAuthID, fields.previous)
				}
			} else {
				body, pinnedAuthID, err = options.Continuations.prepare(body, conversationID, pinnedAuthID)
			}
			if err != nil {
				abort(c, http.StatusConflict, err.Error())
				return
			}
			continuation = &continuationWriter{ResponseWriter: c.Writer}
			c.Writer = continuation
		}
		if !native {
			body, err = escapePromptNULs(body)
			if err != nil {
				abort(c, http.StatusBadRequest, "invalid prompt text")
				return
			}
		}
		var selected atomic.Value
		selected.Store(pinnedAuthID)
		ctx := context.WithValue(c.Request.Context(), metadataKey{}, metadata)
		ctx = usage.WithRawUsageCapture(ctx)
		ctx = handlers.WithPinnedAuthID(ctx, pinnedAuthID)
		ctx = handlers.WithSelectedAuthIDCallback(ctx, func(id string) { selected.Store(id) })
		decorate := options.Decorate
		if options.SnapshotDecorator != nil {
			decorate = options.SnapshotDecorator()
		}
		if decorate != nil {
			ctx = decorate(ctx, registeredAuthID)
		}
		if strings.HasPrefix(model, "opencode/") {
			ctx = opencode.WithRecovery(ctx)
		}
		ctx = handlers.WithExecutionContextDecorator(ctx, func(parent context.Context) context.Context {
			decorated := usage.WithRawUsageCapture(context.WithValue(parent, metadataKey{}, metadata))
			decorated = handlers.WithPinnedAuthID(decorated, pinnedAuthID)
			decorated = handlers.WithSelectedAuthIDCallback(decorated, func(id string) { selected.Store(id) })
			if decorate != nil {
				decorated = decorate(decorated, registeredAuthID)
			}
			if strings.HasPrefix(model, "opencode/") {
				decorated = opencode.WithRecovery(decorated)
			}
			return decorated
		})
		c.Request = c.Request.WithContext(ctx)
		c.Request.Body = io.NopCloser(bytes.NewReader(body))
		c.Request.ContentLength = int64(len(body))
		c.Set(gin.BodyBytesKey, body)
		c.Next()
		if continuation != nil && c.Request.Context().Err() == nil {
			options.Continuations.save(conversationID, body, continuation.completed(), selected.Load().(string))
		}
	}
}

type responseAdmissionFields struct {
	model          ojson.Result
	previous       ojson.Result
	ambiguousModel bool
	duplicate      bool
}

func inspectResponseAdmission(body []byte) responseAdmissionFields {
	var fields responseAdmissionFields
	seen := make(map[string]struct{}, 32)
	util.ParseGJSONBytesNoCopy(body).ForEach(func(key, value ojson.Result) bool {
		name := key.String()
		_, duplicate := seen[name]
		fields.duplicate = fields.duplicate || duplicate
		seen[name] = struct{}{}
		switch name {
		case "model":
			fields.ambiguousModel = fields.ambiguousModel || duplicate || value.Type != ojson.String
			fields.model = value
		case "previous_response_id":
			fields.previous = value
		}
		return true
	})
	return fields
}

// Different JSON readers must not route/account for different occurrences of
// model. Reject duplicates, including escaped-equivalent top-level key names.
// body must already be a valid JSON object; members are walked without copying.
func requestModel(body []byte) (string, error) {
	var model ojson.Result
	found, ambiguous := false, false
	util.ParseGJSONBytesNoCopy(body).ForEach(func(key, value ojson.Result) bool {
		if key.String() != "model" {
			return true
		}
		if found || value.Type != ojson.String {
			ambiguous = true
			return false
		}
		model, found = value, true
		return true
	})
	return checkedRequestModel(model, ambiguous)
}

func checkedRequestModel(value ojson.Result, ambiguous bool) (string, error) {
	if ambiguous {
		return "", errors.New("ambiguous model")
	}
	model := value.String()
	if value.Type != ojson.String || strings.TrimSpace(model) == "" || len(model) > 1024 || strings.IndexFunc(model, unicode.IsControl) >= 0 {
		return "", errors.New("missing or invalid model")
	}
	return strings.Clone(model), nil
}

func abort(c *gin.Context, status int, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": gin.H{"type": "invalid_request_error", "message": message}})
}
