package session

import "strings"

// Legacy reference implementation for equivalence tests.
func messagesRoot(body map[string]any, includeTopLevelSystem bool) ([]string, []canonicalPart) {
	instructions := make([]string, 0)
	if includeTopLevelSystem {
		if system, ok := body["system"]; ok {
			instructions = appendInstruction(instructions, system)
		}
	}
	messages, _ := body["messages"].([]any)
	for _, rawMessage := range messages {
		message, ok := rawMessage.(map[string]any)
		if !ok {
			continue
		}
		role := normalizedString(message["role"])
		switch role {
		case "system", "developer":
			instructions = appendInstruction(instructions, message["content"])
		case "user":
			parts := canonicalParts(message["content"])
			if len(parts) > 0 {
				return instructions, parts
			}
		}
	}
	return instructions, nil
}

func responsesRoot(body map[string]any) ([]string, []canonicalPart) {
	instructions := make([]string, 0)
	if value, ok := body["instructions"]; ok {
		instructions = appendInstruction(instructions, value)
	}
	input, ok := body["input"]
	if !ok {
		return instructions, nil
	}
	if inputString, okString := input.(string); okString {
		return instructions, canonicalParts(inputString)
	}
	items, _ := input.([]any)
	for _, rawItem := range items {
		item, okItem := rawItem.(map[string]any)
		if !okItem {
			continue
		}
		role := normalizedString(item["role"])
		switch role {
		case "system", "developer":
			instructions = appendInstruction(instructions, item["content"])
		case "user":
			parts := canonicalParts(item["content"])
			if len(parts) > 0 {
				return instructions, parts
			}
		}
	}
	return instructions, nil
}

func geminiRoot(body map[string]any) ([]string, []canonicalPart) {
	if req, ok := body["request"].(map[string]any); ok {
		body = req
	}
	instructions := make([]string, 0)
	if value, ok := firstField(body, "systemInstruction", "system_instruction"); ok {
		instructions = appendInstruction(instructions, contentValue(value))
	}
	contents, _ := body["contents"].([]any)
	for _, rawContent := range contents {
		content, okContent := rawContent.(map[string]any)
		if !okContent || !isGeminiUserRole(content) {
			continue
		}
		parts := canonicalParts(contentValue(content))
		if len(parts) > 0 {
			return instructions, parts
		}
	}
	return instructions, nil
}

func isGeminiUserRole(content map[string]any) bool {
	rawRole, exists := content["role"]
	if !exists || rawRole == nil {
		return true
	}
	role, ok := rawRole.(string)
	if !ok {
		return false
	}
	trimmed := strings.ToLower(strings.TrimSpace(role))
	return trimmed == "" || trimmed == "user"
}
