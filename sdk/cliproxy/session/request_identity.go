package session

import (
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	sdktranslator "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
)

const requestIdentityMetadataKey = "cpa:request-identity"

// RequestIdentity owns read-only request analysis. Only SDK-created values are
// accepted; JSON metadata from a client cannot manufacture this type.
type RequestIdentity struct {
	payload   []byte
	root      sessionObject
	firstUser string
	userWire  []string
}

func requestIdentity(payload []byte, metadata map[string]any) *RequestIdentity {
	value, _ := metadata[requestIdentityMetadataKey].(*RequestIdentity)
	if value == nil || len(payload) != len(value.payload) || len(payload) == 0 || &payload[0] != &value.payload[0] {
		return nil
	}
	return value
}

func (identity *RequestIdentity) derive(format sdktranslator.Format, scope string, cacheUser bool) string {
	var fields map[string]ojson.Result
	if len(identity.root.duplicates) == 0 {
		fields = identity.root.fields
	}
	root, first, ok := selectiveCanonicalRootWithFields(format, identity.payload, nil, "", fields)
	if !ok {
		return DeriveID(format, identity.payload, scope)
	}
	if len(root.User) == 0 {
		return ""
	}
	root.CallerScope = strings.TrimSpace(scope)
	identity.firstUser = first
	// Only internal identity forwarding needs to retain the encoded user array.
	identity.userWire = nil
	if cacheUser {
		identity.userWire = canonicalUserWire(root.User)
	}
	return hashRootWithUser(root, identity.userWire)
}

// ForwardDerivedID preserves the destination's caller namespace and the final
// payload's instructions, while reusing unchanged normalized user content.
func ForwardDerivedID(payload []byte, format sdktranslator.Format, scope string, metadata map[string]any) string {
	identity, _ := metadata[requestIdentityMetadataKey].(*RequestIdentity)
	var reuse *RequestIdentity
	var first string
	if identity != nil && identity.userWire != nil {
		reuse, first = identity, identity.firstUser
	}
	indexed := newSessionObject(util.ParseGJSONBytesNoCopy(payload))
	if hasExplicitSessionFromRoot(nil, payload, indexed) {
		return ""
	}
	var fields map[string]ojson.Result
	if len(indexed.duplicates) == 0 {
		fields = indexed.fields
	}
	root, selected, ok := selectiveCanonicalRootWithFields(format, payload, reuse, first, fields)
	if !ok {
		return DeriveID(format, payload, scope)
	}
	reused := reuse != nil && selected == reuse.firstUser
	if len(root.User) == 0 && !reused {
		return ""
	}
	root.CallerScope = strings.TrimSpace(scope)
	if reused {
		return hashRootWithUser(root, reuse.userWire)
	}
	return hashRoot(root)
}

func selectiveCanonicalRoot(format sdktranslator.Format, payload []byte) (canonicalRoot, string, bool) {
	return selectiveCanonicalRootWithFields(format, payload, nil, "", nil)
}

func selectiveCanonicalRootWithFields(format sdktranslator.Format, payload []byte, reuse *RequestIdentity, userRaw string, fields map[string]ojson.Result) (canonicalRoot, string, bool) {
	root := canonicalRoot{Version: identityVersion, Format: format.String()}
	if !ojson.ValidBytes(payload) {
		return root, "", true
	}
	if fields == nil {
		fields = map[string]ojson.Result{}
		util.ParseGJSONBytesNoCopy(payload).ForEach(func(k, v ojson.Result) bool { fields[k.String()] = v; return true })
	}
	var items ojson.Result
	responses := sourceFormatEqual(format, sdktranslator.FormatOpenAIResponse) || sourceFormatEqual(format, sdktranslator.FormatCodex)
	gemini := sourceFormatEqual(format, sdktranslator.FormatGemini) || sourceFormatEqual(format, sdktranslator.FormatAntigravity)
	switch {
	case responses:
		root.Instructions = appendInstruction(root.Instructions, fields["instructions"].Value())
		items = fields["input"]
		if items.Type == ojson.String {
			if reuse == nil || items.Raw != userRaw {
				root.User = canonicalParts(items.String())
			}
			return root, items.Raw, true
		}
	case gemini:
		if req := fields["request"]; req.IsObject() {
			fields = map[string]ojson.Result{}
			req.ForEach(func(k, v ojson.Result) bool { fields[k.String()] = v; return true })
		}
		// JSON null aliases are absent, matching firstField in the map-based path.
		for _, key := range []string{"cachedContent", "cached_content"} {
			if v, exists := fields[key]; exists && v.Type != ojson.Null {
				if v.Type == ojson.String {
					root.Resource = strings.TrimSpace(v.String())
				}
				break
			}
		}
		for _, key := range []string{"systemInstruction", "system_instruction"} {
			if v, ok := fields[key]; ok && v.Type != ojson.Null {
				root.Instructions = appendInstruction(root.Instructions, contentValue(v.Value()))
				break
			}
		}
		items = fields["contents"]
	case sourceFormatEqual(format, sdktranslator.FormatInteractions):
		return root, "", false
	default:
		if sourceFormatEqual(format, sdktranslator.FormatClaude) {
			root.Instructions = appendInstruction(root.Instructions, fields["system"].Value())
		}
		items = fields["messages"]
	}
	first := ""
	streamLargeUser := false
	if !items.IsArray() {
		return root, first, true
	}
	items.ForEach(func(_, item ojson.Result) bool {
		var role, content, parts, text ojson.Result
		contentSeen, partsSeen, textSeen := false, false, false
		item.ForEach(func(k, v ojson.Result) bool {
			switch k.String() {
			case "role":
				role = v
			case "content":
				content = v
				contentSeen = true
			case "parts":
				parts = v
				partsSeen = true
			case "text":
				text = v
				textSeen = true
			}
			return true
		})
		if gemini {
			// Mirror contentValue: null fields fall through to aliases, and a
			// turn whose content fields are all null contributes no parts.
			switch {
			case contentSeen && content.Type != ojson.Null:
			case partsSeen && parts.Type != ojson.Null:
				content = parts
			case textSeen && text.Type != ojson.Null:
				content = text
			case contentSeen || partsSeen || textSeen:
				content = ojson.Result{}
			default:
				content = item
			}
		}
		var kind string
		switch {
		case role.Type == ojson.String:
			kind = strings.ToLower(strings.TrimSpace(role.String()))
			if gemini && kind == "" {
				kind = "user"
			}
		case gemini && (!role.Exists() || role.Type == ojson.Null):
			// Gemini contents default an omitted or null role to user.
			kind = "user"
		default:
			return true
		}
		if kind == "user" {
			if reuse != nil && content.Raw == userRaw && content.Raw != "" {
				first = content.Raw
				return false
			} else if len(content.Raw) >= 1<<20 {
				// Let the streaming root scanner hash large attachments without decoding a DOM.
				streamLargeUser = true
				return false
			} else {
				root.User = canonicalParts(content.Value())
			}
			if len(root.User) > 0 {
				first = content.Raw
				return false
			}
		} else if !gemini && (kind == "system" || kind == "developer") {
			root.Instructions = appendInstruction(root.Instructions, content.Value())
		}
		return true
	})
	return root, first, !streamLargeUser
}

func (*RequestIdentity) String() string { return "request-scoped identity" }
