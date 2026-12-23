package helps

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
)

const (
	codexInputItemIDLimit                 = 64
	codexMessageItemIDPrefix              = "msg"
	codexReasoningItemIDPrefix            = "rs"
	codexFunctionCallItemIDPrefix         = "fc"
	codexCustomToolCallItemIDPrefix       = "ctc"
	codexCustomToolCallOutputItemIDPrefix = "ctco"
	codexWebSearchItemIDPrefix            = "ws"
	codexToolSearchCallItemIDPrefix       = "tsc"

	codexInputItemIDOccupied  uint8 = 1 << 0
	codexInputItemIDPreserved uint8 = 1 << 1
	codexInputItemIDSeen      uint8 = 1 << 2
	codexInputItemIDDuplicate uint8 = 1 << 3
)

// SanitizeCodexInputItemIDs normalizes input item ID characters and prefixes for Codex, removes encrypted
// reasoning items whose IDs exceed the Codex limit, and deterministically shortens
// other overlong input item IDs. Client tool call IDs and their results share
// one portable mapping. Foreign search result records are preserved as
// historical text beside their native search action and source URLs.
func SanitizeCodexInputItemIDs(body []byte) []byte {
	if len(body) == 0 {
		return body
	}
	doc := ojson.NewDoc(body)
	if !SanitizeCodexInputItemIDsDoc(doc) {
		return body
	}
	return doc.Bytes()
}

// SanitizeCodexInputItemIDsDoc normalizes supported input item IDs for Codex in place on doc,
// removes encrypted reasoning items whose IDs exceed the Codex limit, and deterministically
// shortens other overlong input item IDs.
func SanitizeCodexInputItemIDsDoc(doc *ojson.Doc) bool {
	if doc == nil || doc.Len() == 0 {
		return false
	}
	input := doc.Get("input")
	if !input.IsArray() {
		return false
	}

	return sanitizeCodexItems(doc, input.ForEach)
}

func SanitizeCodexInputItemIDsDocWithItems(doc *ojson.Doc, parsed []ojson.Result) bool {
	if doc == nil || doc.Len() == 0 || len(parsed) == 0 {
		return false
	}
	return sanitizeCodexItems(doc, func(visit func(ojson.Result, ojson.Result) bool) {
		for idx, item := range parsed {
			if !visit(ojson.Result{Type: ojson.Number, Num: float64(idx)}, item) {
				break
			}
		}
	})
}

func sanitizeCodexItems(doc *ojson.Doc, each func(func(ojson.Result, ojson.Result) bool)) bool {
	// The normal case needs no edits. Avoid allocating a history-wide plan or
	// collision maps until an item needs repair. Borrow the inspected metadata
	// from large items so a subsequent repair never rescans their attachments.
	var largeItems map[int]codexInputItemFacts
	hasChanges := false
	each(func(index, item ojson.Result) bool {
		facts := inspectCodexInputItem(item)
		if len(item.Raw) >= 64<<10 {
			if largeItems == nil {
				largeItems = make(map[int]codexInputItemFacts)
			}
			largeItems[int(index.Int())] = facts
		}
		hasChanges = facts.drop || facts.rewriteCallID || facts.id != facts.normalizedID ||
			facts.longID || facts.foreignResults.IsArray()
		return !hasChanges
	})
	if !hasChanges {
		return false
	}

	var items []codexInputItemFacts
	hasReferences := false
	each(func(index, item ojson.Result) bool {
		facts, ok := largeItems[int(index.Int())]
		if !ok {
			facts = inspectCodexInputItem(item)
		}
		hasReferences = hasReferences || facts.kind == "item_reference"
		items = append(items, facts)
		return true
	})

	callIDUsed := make(map[string]bool)
	idStates := make(map[string]uint8, len(items))
	for _, item := range items {
		if item.drop {
			continue
		}
		if item.callID != "" && !item.rewriteCallID {
			callIDUsed[item.callID] = true
		}
		if !item.hasID {
			continue
		}
		id := item.normalizedID
		state := idStates[id]
		if state&codexInputItemIDSeen != 0 {
			state |= codexInputItemIDDuplicate
		}
		state |= codexInputItemIDSeen
		if id == item.id {
			state |= codexInputItemIDPreserved
		}
		if !item.longID {
			state |= codexInputItemIDOccupied
		}
		idStates[id] = state
	}

	var mapped map[string]string
	var collisionMapped map[string]string
	var aliases map[string]string
	var callIDs map[string]string
	rebuild := hasReferences
	for _, item := range items {
		if item.foreignResults.IsArray() {
			rebuild = true
			break
		}
	}
	var rebuilt []string
	var dropped []int
	if rebuild {
		rebuilt = make([]string, 0, len(items))
	}
	changed := false
	for idx, item := range items {
		if item.drop {
			if !rebuild {
				dropped = append(dropped, idx)
			}
			changed = true
			continue
		}

		raw := item.raw.Raw
		if item.rewriteCallID {
			original := item.callID
			id := callIDs[original]
			if id == "" {
				normalized := original
				if !isPortableToolCallID(original) {
					normalized = "call_" + base64.RawURLEncoding.EncodeToString([]byte(original))
				}
				id = shortenCodexInputItemID(normalized)
				for attempt := 0; callIDUsed[id]; attempt++ {
					id = codexInputItemIDWithHashSuffix(normalized, attempt)
				}
				if callIDs == nil {
					callIDs = make(map[string]string)
				}
				callIDs[original] = id
				callIDUsed[id] = true
			}
			if !rebuild {
				if err := doc.Set("input."+strconv.Itoa(idx)+".call_id", id); err != nil {
					return false
				}
				changed = true
			} else if part := ojson.NewDocString(raw); part.Set("call_id", id) == nil {
				raw = part.String()
				changed = true
			}
		}
		if item.hasID {
			originalID, id := item.id, item.normalizedID
			if id != originalID && idStates[id]&(codexInputItemIDPreserved|codexInputItemIDDuplicate) != 0 {
				collisionKey := id + "\x00" + originalID
				if collisionID, ok := collisionMapped[collisionKey]; ok {
					id = collisionID
				} else if idStates[id]&codexInputItemIDPreserved == 0 {
					if collisionMapped == nil {
						collisionMapped = make(map[string]string)
					}
					collisionMapped[collisionKey] = id
					idStates[id] |= codexInputItemIDPreserved
				} else {
					rawNormalizedID := normalizeCodexInputItemIDPrefix(item.kind, originalID)
					var collisionID string
					for attempt := 0; ; attempt++ {
						collisionID = codexInputItemIDWithHashSuffix(rawNormalizedID, attempt)
						if idStates[collisionID]&codexInputItemIDOccupied != 0 {
							continue
						}
						if collisionMapped == nil {
							collisionMapped = make(map[string]string)
						}
						collisionMapped[collisionKey] = collisionID
						idStates[collisionID] |= codexInputItemIDOccupied | codexInputItemIDPreserved
						break
					}
					id = collisionID
				}
			}
			if codexInputItemIDTooLong(id) {
				shortened, ok := mapped[id]
				if !ok {
					shortened = shortenCodexInputItemID(id)
					for attempt := 1; ; attempt++ {
						if idStates[shortened]&codexInputItemIDOccupied == 0 {
							break
						}
						shortened = shortenCodexInputItemIDWithAttempt(id, attempt)
					}
					if mapped == nil {
						mapped = make(map[string]string)
					}
					mapped[id] = shortened
					idStates[shortened] |= codexInputItemIDOccupied
				}
				id = shortened
			}

			if id != originalID {
				if !rebuild {
					if err := doc.Set("input."+strconv.Itoa(idx)+".id", id); err != nil {
						return false
					}
					changed = true
				} else if part := ojson.NewDocString(raw); part.Set("id", id) == nil {
					raw = part.String()
					changed = true
					if hasReferences && item.kind != "item_reference" {
						if aliases == nil {
							aliases = make(map[string]string)
						}
						aliases[originalID] = id
					}
				}
			}
		}
		// Foreign search records aren't accepted by Codex as typed search
		// results. Retain the native search action and append the original
		// results as historical text.
		if results := item.foreignResults; results.IsArray() {
			part := ojson.NewDocString(raw)
			_ = part.Delete("results")
			if item.raw.Get("action.type").String() == "search" && !item.raw.Get("action.sources").Exists() {
				var sources []map[string]string
				results.ForEach(func(_, result ojson.Result) bool {
					if url := result.Get("url").String(); url != "" {
						sources = append(sources, map[string]string{"type": "url", "url": url})
					}
					return true
				})
				if len(sources) > 0 {
					_ = part.Set("action.sources", sources)
				}
			}
			rebuilt = append(rebuilt, part.String())
			message, _ := json.Marshal(map[string]any{
				"type": "message", "role": "assistant", "phase": "commentary",
				"content": []map[string]string{{"type": "output_text", "text": "Historical web search results:\n" + results.Raw}},
			})
			rebuilt = append(rebuilt, string(message))
			changed = true
			continue
		}
		if rebuild {
			rebuilt = append(rebuilt, raw)
		}
	}
	if !changed {
		return false
	}
	if !rebuild {
		for i := len(dropped) - 1; i >= 0; i-- {
			if err := doc.Delete("input." + strconv.Itoa(dropped[i])); err != nil {
				return false
			}
		}
		return true
	}
	if len(aliases) > 0 {
		for i, raw := range rebuilt {
			item := ojson.Parse(raw)
			if item.Get("type").String() != "item_reference" {
				continue
			}
			if id := aliases[item.Get("id").String()]; id != "" {
				part := ojson.NewDocString(raw)
				if part.Set("id", id) == nil {
					rebuilt[i] = part.String()
				}
			}
		}
	}

	return doc.SetRawBytes("input", []byte("["+strings.Join(rebuilt, ",")+"]")) == nil
}

type codexInputItemFacts struct {
	raw, foreignResults                ojson.Result
	kind, id, normalizedID, callID     string
	hasID, longID, drop, rewriteCallID bool
}

func inspectCodexInputItem(item ojson.Result) codexInputItemFacts {
	var kind, id, call ojson.Result
	if len(item.Raw) < 64<<10 || !item.IsObject() {
		kind, id, call = item.Get("type"), item.Get("id"), item.Get("call_id")
	} else {
		// One traversal finds all three fields even after a large content
		// array. First occurrence wins, as for a plain Get key.
		item.ForEach(func(key, value ojson.Result) bool {
			switch key.String() {
			case "type":
				if !kind.Exists() {
					kind = value
				}
			case "id":
				if !id.Exists() {
					id = value
				}
			case "call_id":
				if !call.Exists() {
					call = value
				}
			}
			return !kind.Exists() || !id.Exists() || !call.Exists()
		})
	}
	facts := codexInputItemFacts{raw: item, kind: kind.String()}
	if id.Type == ojson.String {
		facts.hasID, facts.id = true, id.String()
		if facts.kind == "reasoning" && codexInputItemIDTooLong(facts.id) {
			if enc := item.Get("encrypted_content"); enc.Type == ojson.String && enc.String() != "" {
				facts.drop = true
				return facts
			}
		}
		facts.normalizedID = normalizeCodexInputItemID(facts.kind, facts.id)
		facts.longID = codexInputItemIDTooLong(facts.normalizedID)
	}
	if call.Type == ojson.String {
		facts.callID = call.String()
		facts.rewriteCallID = facts.callID != "" &&
			(len(facts.callID) > codexInputItemIDLimit || !isPortableToolCallID(facts.callID))
	}
	if facts.kind == "web_search_call" {
		if results := item.Get("results"); results.IsArray() {
			results.ForEach(func(_, result ojson.Result) bool {
				if !result.Get("type").Exists() {
					facts.foreignResults = results
					return false
				}
				return true
			})
		}
	}
	return facts
}

func codexInputItemIDTooLong(id string) bool {
	return len(id) > codexInputItemIDLimit && utf8.RuneCountInString(id) > codexInputItemIDLimit
}

func normalizeCodexInputItemID(kind, id string) string {
	if kind == "item_reference" {
		return id
	}
	normalized := normalizeCodexInputItemIDPrefix(kind, id)
	if codexInputItemIDTooLong(normalized) {
		return normalized
	}
	return sanitizeCodexInputItemIDChars(normalized)
}

func normalizeCodexInputItemIDPrefix(kind, id string) string {
	var prefix string
	switch kind {
	case "message":
		prefix = codexMessageItemIDPrefix
	case "reasoning":
		prefix = codexReasoningItemIDPrefix
	case "function_call":
		prefix = codexFunctionCallItemIDPrefix
	case "custom_tool_call":
		prefix = codexCustomToolCallItemIDPrefix
	case "custom_tool_call_output":
		prefix = codexCustomToolCallOutputItemIDPrefix
	case "web_search_call":
		if id == "" || isPortableToolCallID(id) {
			return id
		}
		prefix = codexWebSearchItemIDPrefix
	case "tool_search_call":
		if after, ok := strings.CutPrefix(id, "ts_"); ok && after != "" {
			return codexToolSearchCallItemIDPrefix + "_" + after
		}
		prefix = codexToolSearchCallItemIDPrefix
	default:

		return id
	}
	if prefix == "" || id == "" || strings.HasPrefix(id, prefix) {
		return id
	}
	return prefix + "_" + id
}

func sanitizeCodexInputItemIDChars(id string) string {
	if id == "" || isPortableToolCallID(id) {
		return id
	}
	var b strings.Builder
	b.Grow(len(id))
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func shortenCodexInputItemID(id string) string {
	return shortenCodexInputItemIDWithAttempt(id, 0)
}

func shortenCodexInputItemIDWithAttempt(id string, attempt int) string {
	runes := []rune(id)
	if len(runes) <= codexInputItemIDLimit {
		return id
	}
	return codexInputItemIDWithHashSuffixRunes(id, runes, attempt)
}

func codexInputItemIDWithHashSuffix(id string, attempt int) string {
	return codexInputItemIDWithHashSuffixRunes(id, []rune(id), attempt)
}

func codexInputItemIDWithHashSuffixRunes(id string, runes []rune, attempt int) string {
	hashInput := id
	if attempt > 0 {
		hashInput += "\x00" + strconv.Itoa(attempt)
	}
	sum := sha256.Sum256([]byte(hashInput))
	suffix := "_" + hex.EncodeToString(sum[:8])
	prefixLength := codexInputItemIDLimit - len(suffix)
	if len(runes) < prefixLength {
		prefixLength = len(runes)
	}
	return sanitizeCodexInputItemIDChars(string(runes[:prefixLength])) + suffix
}
