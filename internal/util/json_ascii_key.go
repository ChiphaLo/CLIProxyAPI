package util

import (
	"bytes"
	"strings"
)

// MayContainLowercaseJSONMarker is a negative filter, not a JSON parser.
// quoted must be a JSON string containing only [a-z0-9_]. Escapes that could
// spell any of those characters take the parsed path; unrelated escapes
// such as those emitted for HTML punctuation don't force a history scan.
func MayContainLowercaseJSONMarker(body []byte, quoted string) bool {
	if ContainsQuotedJSONMarker(body, quoted) {
		return true
	}
	for len(body) >= 6 {
		i := bytes.IndexByte(body, '\\')
		if i < 0 || i+6 > len(body) {
			return false
		}
		if string(body[i+1:i+4]) == "u00" && lowerASCIINameEscape(body[i+4], body[i+5]) {
			return true
		}
		body = body[i+1:]
	}
	return false
}

// MayContainLowercaseJSONMarkerString is the same filter for JSON spans.
func MayContainLowercaseJSONMarkerString(body, quoted string) bool {
	// Avoid a wide substring search across large inline binary strings. The
	// single-byte search skips straight to the sparse JSON quote boundaries.
	for rest := body; len(rest) >= len(quoted); {
		i := strings.IndexByte(rest, '"')
		if i < 0 {
			break
		}
		if strings.HasPrefix(rest[i:], quoted) {
			return true
		}
		rest = rest[i+1:]
	}
	for len(body) >= 6 {
		i := strings.IndexByte(body, '\\')
		if i < 0 || i+6 > len(body) {
			return false
		}
		if body[i+1:i+4] == "u00" && lowerASCIINameEscape(body[i+4], body[i+5]) {
			return true
		}
		body = body[i+1:]
	}
	return false
}

// ContainsQuotedJSONMarker searches for the literal quoted JSON string.
// This deliberately does not interpret escapes.
func ContainsQuotedJSONMarker(body []byte, quoted string) bool {
	for len(body) >= len(quoted) {
		i := bytes.IndexByte(body, '"')
		if i < 0 {
			return false
		}
		if bytes.HasPrefix(body[i:], []byte(quoted)) {
			return true
		}
		body = body[i+1:]
	}
	return false
}

func lowerASCIINameEscape(hi, lo byte) bool {
	return hi == '6' || hi == '7' || (hi == '5' && (lo == 'f' || lo == 'F')) ||
		(hi == '3' && lo >= '0' && lo <= '9')
}
