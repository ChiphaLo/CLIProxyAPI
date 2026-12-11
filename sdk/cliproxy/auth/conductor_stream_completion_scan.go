package auth

import "bytes"

// completionFlagsMayMatter reports whether the JSON object rawJSON may carry a
// completion or incomplete marker for jsonObjectCompletionFlagsWithInteractions.
//
// It returns false only when the payload is an object whose top-level members
// are all irrelevant to the classifier and whose "type" member, if any, is a
// plain string the classifier ignores. For such payloads the classifier always
// returns (false, false), including when the payload is not valid JSON, so the
// full decode can be skipped. Anything unusual (escaped keys, duplicate or
// non-string "type", truncated input) returns true and keeps the full decode.
func completionFlagsMayMatter(rawJSON []byte) bool {
	i := skipCompletionJSONSpace(rawJSON, 0)
	if i >= len(rawJSON) || rawJSON[i] != '{' {
		return true
	}
	i++
	sawType := false
	for {
		i = skipCompletionJSONSpace(rawJSON, i)
		if i >= len(rawJSON) {
			return true
		}
		if rawJSON[i] == '}' {
			return false
		}
		if rawJSON[i] != '"' {
			return true
		}
		keyEnd, ok := plainCompletionJSONStringEnd(rawJSON, i)
		if !ok {
			return true
		}
		key := rawJSON[i+1 : keyEnd]
		i = skipCompletionJSONSpace(rawJSON, keyEnd+1)
		if i >= len(rawJSON) || rawJSON[i] != ':' {
			return true
		}
		i = skipCompletionJSONSpace(rawJSON, i+1)
		if i >= len(rawJSON) {
			return true
		}
		switch string(key) {
		case "type":
			if sawType || rawJSON[i] != '"' {
				return true
			}
			sawType = true
			valueEnd, okValue := plainCompletionJSONStringEnd(rawJSON, i)
			if !okValue || completionEventTypeMayMatter(rawJSON[i+1:valueEnd]) {
				return true
			}
			i = valueEnd + 1
		case "error", "status", "response", "incomplete_details", "object", "interaction",
			"event_type", "finish_reason", "choices", "candidates":
			return true
		default:
			end := skipCompletionJSONValue(rawJSON, i)
			if end < 0 {
				return true
			}
			i = end
		}
		i = skipCompletionJSONSpace(rawJSON, i)
		if i >= len(rawJSON) {
			return true
		}
		switch rawJSON[i] {
		case ',':
			i++
		case '}':
			return false
		default:
			return true
		}
	}
}

// completionEventTypeMayMatter reports whether an unescaped "type" value can
// influence the completion classifier. Values with surrounding whitespace or
// non-ASCII bytes are reported as relevant so trimming rules never diverge.
func completionEventTypeMayMatter(eventType []byte) bool {
	if len(eventType) == 0 {
		return false
	}
	for _, c := range eventType {
		if c <= ' ' || c >= 0x80 {
			return true
		}
	}
	switch string(eventType) {
	case "response.incomplete", "response.failed", "response.cancelled", "response.canceled", "error",
		"response.completed", "response.done", "message_stop", "message_delta", "finish":
		return true
	}
	return bytes.HasPrefix(eventType, []byte("interaction."))
}

func skipCompletionJSONSpace(data []byte, i int) int {
	for i < len(data) {
		switch data[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

// plainCompletionJSONStringEnd returns the index of the closing quote of the
// string starting at data[start], or false when the string is unterminated or
// contains an escape sequence.
func plainCompletionJSONStringEnd(data []byte, start int) (int, bool) {
	for i := start + 1; i < len(data); i++ {
		switch data[i] {
		case '"':
			return i, true
		case '\\':
			return 0, false
		}
	}
	return 0, false
}

// skipCompletionJSONString returns the index just past the string starting at
// data[start], or -1 when it is unterminated.
func skipCompletionJSONString(data []byte, start int) int {
	i := start + 1
	for {
		idx := bytes.IndexByte(data[i:], '"')
		if idx < 0 {
			return -1
		}
		end := i + idx
		backslashes := 0
		for j := end - 1; j >= start+1 && data[j] == '\\'; j-- {
			backslashes++
		}
		if backslashes%2 == 0 {
			return end + 1
		}
		i = end + 1
	}
}

// skipCompletionJSONValue returns the index just past the JSON value starting
// at data[start], or -1 when the value is truncated. It does not validate the
// value; callers only rely on it to find member boundaries.
func skipCompletionJSONValue(data []byte, start int) int {
	switch data[start] {
	case '"':
		return skipCompletionJSONString(data, start)
	case '{', '[':
		depth := 0
		for i := start; i < len(data); {
			switch data[i] {
			case '"':
				end := skipCompletionJSONString(data, i)
				if end < 0 {
					return -1
				}
				i = end
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1
				}
			}
			i++
		}
		return -1
	default:
		for i := start; i < len(data); i++ {
			switch data[i] {
			case ',', '}', ']', ' ', '\t', '\n', '\r':
				return i
			}
		}
		return len(data)
	}
}
