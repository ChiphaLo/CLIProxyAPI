package helps

import (
	"testing"

	"github.com/MoeForge/moego/ojson"
)

func TestNormalizeTranslatedClaudeSystemTurnsDoc(t *testing.T) {
	const input = `{"messages":[
		{"role":"user","content":"start"},
		{"role":"system","content":"valid prefix"},
		{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"read","input":{}}]},
		{"role":"system","content":[],"output_config":{"effort":"high"}},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"result"}]},
		{"role":"system","content":[{"type":"text","text":"first","cache_control":{"type":"ephemeral","ttl":"1h"}}]},
		{"role":"system","content":[],"output_config":{"effort":"max"}},
		{"role":"user","content":"extra user content"},
		{"role":"system","content":"second"},
		{"role":"assistant","content":"next"},
		{"role":"user","content":"last user"},
		{"role":"system","content":"third"},
		{"role":"system","content":"fourth"}
	]}`
	doc := ojson.NewDocString(input)
	NormalizeTranslatedClaudeSystemTurnsDoc(doc)
	root := ojson.ParseBytes(doc.Bytes())
	if got := root.Get("messages.#.role").Raw; got != `["user","system","assistant","system","user","system","user","system","assistant","user","system"]` {
		t.Fatalf("roles = %s", got)
	}
	for path, want := range map[string]string{
		"messages.1.content":                     "valid prefix",
		"messages.3.output_config.effort":        "high",
		"messages.4.content.0.tool_use_id":       "toolu_1",
		"messages.5.output_config.effort":        "max",
		"messages.6.content":                     "extra user content",
		"messages.7.content.0.text":              "first",
		"messages.7.content.0.cache_control.ttl": "1h",
		"messages.7.content.1.text":              "second",
		"messages.10.content.0.text":             "third",
		"messages.10.content.1.text":             "fourth",
	} {
		if got := root.Get(path).String(); got != want {
			t.Errorf("%s = %q, want %q", path, got, want)
		}
	}
	normalized := string(doc.Bytes())
	NormalizeTranslatedClaudeSystemTurnsDoc(doc)
	if got := string(doc.Bytes()); got != normalized {
		t.Fatalf("second pass changed normalized messages")
	}
}
