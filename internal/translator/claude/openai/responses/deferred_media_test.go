package responses

import (
	"strings"
	"testing"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
)

func TestDeferredMediaPreservesLargeAndEscapedSources(t *testing.T) {
	data := strings.Repeat("ABC+/=&<>\"\\\n", 10000)
	part := map[string]any{"type": "input_image", "image_url": "data:image/png;base64," + data}
	file := map[string]any{"type": "input_file", "file_data": "data:application/pdf;base64," + data}
	body, _ := json.Marshal(map[string]any{"input": []any{
		map[string]any{"role": "user", "content": []any{part, file}},
		map[string]any{"type": "function_call", "call_id": "call_1", "name": "read", "arguments": "{}"},
		map[string]any{"type": "function_call_output", "call_id": "call_1", "output": []any{part, file}},
	}, "tools": []any{map[string]any{"type": "function", "name": "read", "parameters": map[string]any{"type": "object"}}}})
	out, err := ConvertOpenAIResponsesRequestToClaude("claude-opus-5-5", body, true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "cpa-media:") {
		t.Fatal("internal handle leaked")
	}
	root := ojson.ParseBytes(out)
	var count int
	var walk func(ojson.Result)
	walk = func(value ojson.Result) {
		if value.IsObject() {
			if source := value.Get("source.data"); source.Exists() {
				if source.String() != data {
					t.Fatal("media changed")
				}
				count++
			}
		}
		value.ForEach(func(_, v ojson.Result) bool {
			if v.IsArray() || v.IsObject() {
				walk(v)
			}
			return true
		})
	}
	walk(root)
	if count != 4 {
		t.Fatalf("media blocks = %d, want 4", count)
	}
}

func TestClaudeResponsesLegacyDOCXPassthrough(t *testing.T) {
	const mime = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	data := strings.Repeat("UEsD", 2048) // Large enough to exercise deferred media hydration.
	for _, tc := range []struct {
		name, fileData, filename string
	}{
		{name: "explicit MIME", fileData: "data:" + mime + ";base64," + data},
		{name: "filename inference", fileData: data, filename: "notes.DOCX"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := map[string]any{"type": "input_file", "file_data": tc.fileData, "filename": tc.filename}
			body, err := json.Marshal(map[string]any{
				"input": []any{
					map[string]any{"type": "message", "role": "user", "content": []any{
						map[string]any{"type": "input_text", "text": "Read the attached Word file."}, file,
					}},
					map[string]any{"type": "function_call", "name": "read", "call_id": "call_docx", "arguments": "{}"},
					map[string]any{"type": "function_call_output", "call_id": "call_docx", "output": []any{file}},
				},
				"tools": []any{map[string]any{"type": "function", "name": "read", "parameters": map[string]any{"type": "object"}}},
			})
			if err != nil {
				t.Fatal(err)
			}
			out, err := ConvertOpenAIResponsesRequestToClaude("claude-opus-5-5", body, true)
			if err != nil {
				t.Fatal(err)
			}
			root := ojson.ParseBytes(out)
			for _, path := range []string{"messages.0.content.1", "messages.2.content.0.content.0"} {
				part := root.Get(path)
				if part.Get("type").String() != "document" ||
					part.Get("source.type").String() != "base64" ||
					part.Get("source.media_type").String() != mime ||
					part.Get("source.data").String() != data {
					t.Fatalf("%s did not preserve the DOCX MIME and Base64 payload", path)
				}
			}
			if got := root.Get("messages.2.content.0.tool_use_id").String(); got != "call_docx" {
				t.Fatalf("tool result lost its pairing: %q", got)
			}
		})
	}
}
