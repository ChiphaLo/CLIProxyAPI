package responses

import (
	"strconv"
	"strings"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
	translatorcommon "github.com/router-for-me/CLIProxyAPI/v8/internal/translator/common"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
	log "github.com/sirupsen/logrus"
)

func ConvertOpenAIResponsesRequestToCodex(modelName string, inputRawJSON []byte, _ bool) ([]byte, error) {
	rawJSON := inputRawJSON
	get := util.IndexRootFields(util.ParseGJSONBytesNoCopy(rawJSON))
	var doc *ojson.Doc
	ensureDoc := func() *ojson.Doc {
		if doc == nil {
			doc = ojson.NewDoc(rawJSON)
		}
		return doc
	}

	inputResult := get("input")
	if inputResult.Type == ojson.String {
		input, _ := ojson.SetBytes([]byte(`[{"type":"message","role":"user","content":[{"type":"input_text","text":""}]}]`), "0.content.0.text", inputResult.String())
		_ = ensureDoc().SetRawBytes("input", input)
		inputResult = util.ParseGJSONBytesNoCopy(input)
	}

	setCodexRequiredBoolDoc(get, ensureDoc, "stream", true)
	setCodexRequiredBoolDoc(get, ensureDoc, "store", false)
	if get("parallel_tool_calls").Type != ojson.False {
		setCodexRequiredBoolDoc(get, ensureDoc, "parallel_tool_calls", true)
	}
	setCodexRequiredIncludeDoc(get, ensureDoc)
	// Preserve max_output_tokens and fill it from legacy token limits when unset.
	if maxOutputTokens := get("max_output_tokens"); !maxOutputTokens.Exists() || maxOutputTokens.Type == ojson.Null {
		for _, path := range []string{"max_completion_tokens", "max_tokens"} {
			if v := get(path); v.Type == ojson.Number {
				_ = ensureDoc().Set("max_output_tokens", v.Int())
				break
			}
		}
	}
	deleteCodexRequestFieldsDoc(get, ensureDoc, "max_completion_tokens", "max_tokens", "temperature", "top_p")
	if serviceTier := get("service_tier"); serviceTier.Exists() {
		if serviceTier.Type == ojson.String {
			switch strings.ToLower(strings.TrimSpace(serviceTier.String())) {
			case "priority", "fast":
				if serviceTier.String() != "priority" {
					_ = ensureDoc().Set("service_tier", "priority")
				}
			case "ultrafast":
				if serviceTier.String() != "ultrafast" {
					_ = ensureDoc().Set("service_tier", "ultrafast")
				}
			default:
				_ = ensureDoc().Delete("service_tier")
			}
		} else {
			_ = ensureDoc().Delete("service_tier")
		}
	}

	deleteCodexRequestFieldsDoc(get, ensureDoc, "truncation", "prompt_cache_options", "prompt_cache_retention")
	inputResult = stripCodexResponsesCacheBreakpointsDoc(rawJSON, inputResult, ensureDoc)
	applyResponsesCompactionCompatibilityDoc(get, ensureDoc)

	// Delete the user field as it is not supported by the Codex upstream.
	deleteCodexRequestFieldsDoc(get, ensureDoc, "user")

	normalizeCodexHistoryDoc(inputResult, ensureDoc)
	normalizeCodexBuiltinToolsDoc(rawJSON, ensureDoc)
	if util.MayContainLowercaseJSONMarkerString(inputResult.Raw, `"function_call_output"`) || util.MayContainLowercaseJSONMarkerString(inputResult.Raw, `"custom_tool_call_output"`) {
		if doc != nil {
			inputResult = doc.Get("input")
		}
		translatorcommon.SanitizeOrphanResponsesToolOutputsInputDoc(inputResult, ensureDoc)
	}

	if doc != nil {
		return doc.Bytes(), nil
	}
	return rawJSON, nil
}

// normalizeCodexHistoryDoc edits only the affected slots. A traversal handles
// system roles and blank function arguments without re-encoding the input array.
func normalizeCodexHistoryDoc(inputResult ojson.Result, ensureDoc func() *ojson.Doc) {
	if !inputResult.IsArray() {
		return
	}
	inputResult.ForEach(func(index, item ojson.Result) bool {
		if !item.IsObject() {
			return true
		}
		if item.Get("role").String() == "system" {
			_ = ensureDoc().Set("input."+strconv.Itoa(int(index.Int()))+".role", "developer")
		}
		if item.Get("type").String() == "function_call" {
			if args := item.Get("arguments"); args.Type == ojson.String && strings.TrimSpace(args.String()) == "" {
				_ = ensureDoc().Set("input."+strconv.Itoa(int(index.Int()))+".arguments", "{}")
			}
		}
		return true
	})
}

func setCodexRequiredBoolDoc(get func(string) ojson.Result, ensureDoc func() *ojson.Doc, path string, value bool) {
	current := get(path)
	if value && current.Type == ojson.True || !value && current.Type == ojson.False {
		return
	}
	_ = ensureDoc().Set(path, value)
}

const codexRequiredIncludeReasoning = "reasoning.encrypted_content"

// codexAllowedOptionalIncludes lists the Codex-verified optional include values
// preserved by the Responses-to-Codex translator in canonical order.
var codexAllowedOptionalIncludes = [...]string{
	"web_search_call.action.sources",
	"web_search_call.results",
	"output.encrypted_content",
}

func codexAllowedOptionalIncludeIndex(value string) int {
	for i, allowed := range codexAllowedOptionalIncludes {
		if value == allowed {
			return i
		}
	}
	return -1
}

func setCodexRequiredIncludeDoc(get func(string) ojson.Result, ensureDoc func() *ojson.Doc) {
	current := get("include")
	var present [len(codexAllowedOptionalIncludes)]bool
	hasOptional := false
	if current.IsArray() {
		values := current.Array()
		hasReasoning := false
		alreadyCanonical := len(values) > 0 && values[0].Type == ojson.String && values[0].String() == codexRequiredIncludeReasoning
		lastOptionalIdx := -1
		for i, value := range values {
			if value.Type != ojson.String {
				alreadyCanonical = false
				continue
			}
			entry := value.String()
			if entry == codexRequiredIncludeReasoning {
				if i != 0 || hasReasoning {
					alreadyCanonical = false
				}
				hasReasoning = true
				continue
			}
			optIdx := codexAllowedOptionalIncludeIndex(entry)
			if optIdx < 0 {
				alreadyCanonical = false
				continue
			}
			if present[optIdx] || optIdx <= lastOptionalIdx {
				alreadyCanonical = false
			}
			present[optIdx] = true
			hasOptional = true
			lastOptionalIdx = optIdx
		}
		if alreadyCanonical && hasReasoning {
			return
		}
	}

	if !hasOptional {
		_ = ensureDoc().SetRawBytes("include", []byte(`["reasoning.encrypted_content"]`))
		return
	}
	encoded := make([]byte, 0, 128)
	encoded = append(encoded, `["reasoning.encrypted_content"`...)
	for i, allowed := range codexAllowedOptionalIncludes {
		if !present[i] {
			continue
		}
		encoded = append(encoded, `,"`...)
		encoded = append(encoded, allowed...)
		encoded = append(encoded, '"')
	}
	encoded = append(encoded, ']')
	_ = ensureDoc().SetRawBytes("include", encoded)
}

func deleteCodexRequestFieldsDoc(get func(string) ojson.Result, ensureDoc func() *ojson.Doc, paths ...string) {
	for _, path := range paths {
		if !get(path).Exists() {
			continue
		}
		_ = ensureDoc().Delete(path)
	}
}

// stripCodexResponsesCacheBreakpointsDoc removes any "prompt_cache_breakpoint" hint
// attached to input items: inside content-part arrays (message input[].content[]
// and function_call_output input[].output[]) or as an item-level field. Some
// clients (e.g. GitHub Copilot CLI) attach this field per content item when
// targeting the OpenAI Responses format. Codex Responses rejects it outright:
// {"error":{"message":"prompt_cache_breakpoint is not supported on this model", ...}}.
// The top-level prompt_cache_options strip above does not cover these nested cases.
func stripCodexResponsesCacheBreakpointsDoc(rawJSON []byte, input ojson.Result, ensureDoc func() *ojson.Doc) ojson.Result {
	if !util.ContainsQuotedJSONMarker(rawJSON, `"prompt_cache_breakpoint"`) {
		return input
	}
	if !input.IsArray() {
		return input
	}

	inputItems := input.Array()
	if len(inputItems) == 0 {
		return input
	}

	changed := false
	rebuiltInput := make([][]byte, 0, len(inputItems))
	for _, item := range inputItems {
		var itemDoc *ojson.Doc
		ensureItemDoc := func() *ojson.Doc {
			if itemDoc == nil {
				itemDoc = ojson.NewDocString(item.Raw)
			}
			return itemDoc
		}
		for _, arrayPath := range []string{"content", "output"} {
			arrayResult := item.Get(arrayPath)
			if !arrayResult.IsArray() {
				continue
			}
			updatedArray, arrayChanged := stripPromptCacheBreakpointFromContent(arrayResult)
			if !arrayChanged {
				continue
			}
			if errSet := ensureItemDoc().SetRawBytes(arrayPath, updatedArray); errSet == nil {
				changed = true
			}
		}
		if item.Get("prompt_cache_breakpoint").Exists() {
			if errDelete := ensureItemDoc().Delete("prompt_cache_breakpoint"); errDelete == nil {
				changed = true
			}
		}
		if itemDoc != nil {
			rebuiltInput = append(rebuiltInput, itemDoc.Bytes())
		} else {
			rebuiltInput = append(rebuiltInput, []byte(item.Raw))
		}
	}
	if !changed {
		return input
	}

	joined := translatorcommon.JoinRawArray(rebuiltInput)
	_ = ensureDoc().SetRawBytes("input", joined)
	return util.ParseGJSONBytesNoCopy(joined)
}

// stripPromptCacheBreakpointFromContent removes "prompt_cache_breakpoint" from each
// content part that carries it and reports whether anything changed.
func stripPromptCacheBreakpointFromContent(content ojson.Result) ([]byte, bool) {
	parts := content.Array()
	hasBreakpoint := false
	for _, part := range parts {
		if part.Get("prompt_cache_breakpoint").Exists() {
			hasBreakpoint = true
			break
		}
	}
	if !hasBreakpoint {
		return nil, false
	}

	changed := false
	rebuiltParts := make([][]byte, 0, len(parts))
	for _, part := range parts {
		partRaw := []byte(part.Raw)
		if part.Get("prompt_cache_breakpoint").Exists() {
			if updated, errDelete := ojson.DeleteBytes(partRaw, "prompt_cache_breakpoint"); errDelete == nil {
				partRaw = updated
				changed = true
			}
		}
		rebuiltParts = append(rebuiltParts, partRaw)
	}
	if !changed {
		return nil, false
	}
	return translatorcommon.JoinRawArray(rebuiltParts), true
}

// applyResponsesCompactionCompatibility handles OpenAI Responses context_management.compaction
// for Codex upstream compatibility.
//
// Codex /responses currently rejects context_management with:
// {"detail":"Unsupported parameter: context_management"}.
//
// Compatibility strategy:
// 1) Remove context_management before forwarding to Codex upstream.
func applyResponsesCompactionCompatibilityDoc(get func(string) ojson.Result, ensureDoc func() *ojson.Doc) {
	if !get("context_management").Exists() {
		return
	}
	_ = ensureDoc().Delete("context_management")
}

// convertSystemRoleToDeveloper traverses the input array and converts any message items
// with role "system" to role "developer". This is necessary because Codex API does not
// accept "system" role in the input array.
func convertSystemRoleToDeveloper(rawJSON []byte) []byte {
	return convertSystemRoleToDeveloperWithInput(rawJSON, util.GetGJSONBytesNoCopy(rawJSON, "input"))
}

func convertSystemRoleToDeveloperWithInput(rawJSON []byte, inputResult ojson.Result) []byte {
	if !inputResult.IsArray() {
		return rawJSON
	}

	inputItems := inputResult.Array()
	if len(inputItems) == 0 {
		return rawJSON
	}

	hasSystemRole := false
	for _, item := range inputItems {
		if item.IsObject() && item.Get("role").String() == "system" {
			hasSystemRole = true
			break
		}
	}
	if !hasSystemRole {
		return rawJSON
	}

	changed := false
	rebuiltInput := make([]json.RawMessage, 0, len(inputItems))
	for _, item := range inputItems {
		itemRaw := []byte(item.Raw)
		if item.IsObject() && item.Get("role").String() == "system" {
			updatedItem, errSetItem := ojson.SetRawBytes(itemRaw, "role", []byte(`"developer"`))
			if errSetItem != nil {
				return rawJSON
			}
			itemRaw = updatedItem
			changed = true
		}
		rebuiltInput = append(rebuiltInput, json.RawMessage(itemRaw))
	}
	if !changed {
		return rawJSON
	}

	inputRaw, errMarshalInput := json.Marshal(rebuiltInput)
	if errMarshalInput != nil {
		return rawJSON
	}
	updated, errSetInput := ojson.SetRawBytes(rawJSON, "input", inputRaw)
	if errSetInput != nil {
		return rawJSON
	}
	return updated
}

// normalizeCodexBuiltinToolsDoc rewrites legacy/preview built-in tool variants to the
// stable names expected by the current Codex upstream.
func normalizeCodexBuiltinToolsDoc(rawJSON []byte, ensureDoc func() *ojson.Doc) {
	normalizeCodexBuiltinToolArrayDoc(rawJSON, ensureDoc, "tools")
	normalizeCodexBuiltinToolAtPathDoc(rawJSON, ensureDoc, "tool_choice.type")
	normalizeCodexBuiltinToolArrayDoc(rawJSON, ensureDoc, "tool_choice.tools")
}

func normalizeCodexBuiltinToolArrayDoc(rawJSON []byte, ensureDoc func() *ojson.Doc, path string) {
	tools := ojson.GetBytesNoCopy(rawJSON, path)
	if !tools.IsArray() {
		return
	}

	changed := false
	var toolItems [][]byte
	tools.ForEach(func(_, tool ojson.Result) bool {
		item := []byte(tool.Raw)
		currentType := tool.Get("type").String()
		normalizedType := normalizeCodexBuiltinToolType(currentType)
		if normalizedType != "" {
			updated, errSetType := ojson.SetBytes(item, "type", normalizedType)
			if errSetType == nil {
				item = updated
				changed = true
				log.Debugf("codex responses: normalized builtin tool type at %s.%d.type from %q to %q", path, len(toolItems), currentType, normalizedType)
			}
		}
		toolItems = append(toolItems, item)
		return true
	})
	if !changed {
		return
	}

	_ = ensureDoc().SetRawBytes(path, translatorcommon.JoinRawArray(toolItems))
}

func normalizeCodexBuiltinToolAtPathDoc(rawJSON []byte, ensureDoc func() *ojson.Doc, path string) {
	currentType := ojson.GetBytesNoCopy(rawJSON, path).String()
	normalizedType := normalizeCodexBuiltinToolType(currentType)
	if normalizedType == "" {
		return
	}

	if errSet := ensureDoc().Set(path, normalizedType); errSet != nil {
		return
	}

	log.Debugf("codex responses: normalized builtin tool type at %s from %q to %q", path, currentType, normalizedType)
}

// normalizeCodexBuiltinToolType centralizes the current known Codex Responses
// built-in tool alias compatibility. If Codex introduces more legacy aliases,
// extend this helper instead of adding path-specific rewrite logic elsewhere.
func normalizeCodexBuiltinToolType(toolType string) string {
	switch toolType {
	case "web_search_preview", "web_search_preview_2025_03_11":
		return "web_search"
	default:
		return ""
	}
}
