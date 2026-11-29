package helps

import (
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/translator/common"
)

// NormalizeTranslatedClaudeSystemTurnsDoc repairs system turns produced by
// Responses translation and request preparation. A text-bearing system turn
// must be immediately before the next assistant turn or at the end.
func NormalizeTranslatedClaudeSystemTurnsDoc(doc *ojson.Doc) {
	NormalizeTranslatedClaudeSystemTurnsFromMessages(doc, doc.Get("messages").Array())
}

// NormalizeTranslatedClaudeSystemTurnsFromMessages reads the caller's current,
// immutable snapshot of messages and reports whether placement changed.
func NormalizeTranslatedClaudeSystemTurnsFromMessages(doc *ojson.Doc, messages []ojson.Result) bool {
	isInstruction := func(message ojson.Result) bool {
		// Directive-only turns and any other output_config-bearing turns are
		// not synthesized by the Responses system-text conversion.
		return message.Get("role").String() == "system" && !message.Get("output_config").Exists()
	}

	// Leave the correctly positioned prefix byte-for-byte unchanged.
	start := -1
	for i := 0; i+1 < len(messages); i++ {
		if isInstruction(messages[i]) && messages[i+1].Get("role").String() != "assistant" {
			start = i
			break
		}
	}
	if start < 0 {
		return false
	}

	out := make([]string, 0, len(messages))
	for _, message := range messages[:start] {
		out = append(out, message.Raw)
	}
	var pending []ojson.Result
	flush := func() {
		switch len(pending) {
		case 0:
		case 1:
			out = append(out, pending[0].Raw)
		default:
			var blocks [][]byte
			for _, message := range pending {
				content := message.Get("content")
				if content.Type == ojson.String {
					block := ojson.NewDocString(`{"type":"text"}`)
					_ = block.Set("text", content.String())
					blocks = append(blocks, block.Bytes())
					continue
				}
				for _, part := range content.Array() {
					blocks = append(blocks, []byte(part.Raw))
				}
			}
			message := ojson.NewDocString(pending[0].Raw)
			_ = message.SetRawBytes("content", common.JoinRawArray(blocks))
			out = append(out, message.String())
		}
		pending = pending[:0]
	}
	for _, message := range messages[start:] {
		if isInstruction(message) {
			pending = append(pending, message)
			continue
		}
		if message.Get("role").String() == "assistant" {
			flush()
		}
		out = append(out, message.Raw)
	}
	flush()
	return common.SetRawStringArrayDoc(doc, "messages", out) == nil
}
