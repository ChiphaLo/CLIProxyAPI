package gateway

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/util"
)

// escapePromptNULs runs after continuation expansion. Only prompt strings are
// rewritten: tool arguments, opaque payloads and literal backslash escapes stay intact.
func escapePromptNULs(body []byte) ([]byte, error) {
	const marker = `\u0000`
	if !bytes.Contains(body, []byte(marker)) {
		return body, nil
	}
	root := util.ParseGJSONBytesNoCopy(body)
	var doc *ojson.Doc
	var err error
	text := func(path string, v ojson.Result) {
		if err != nil || v.Type != ojson.String || !strings.Contains(v.Raw, marker) {
			return
		}
		s := v.String()
		if !strings.ContainsRune(s, 0) {
			return
		}
		if doc == nil {
			doc = ojson.NewDoc(body)
		}
		err = doc.Set(path, strings.ReplaceAll(s, "\x00", marker))
	}
	parts := func(path string, v ojson.Result) {
		if !v.IsArray() {
			text(path, v)
			return
		}
		v.ForEach(func(i, p ojson.Result) bool {
			if strings.Contains(p.Raw, marker) {
				at := path + "." + strconv.Itoa(int(i.Int()))
				if p.Type == ojson.String {
					text(at, p)
				} else {
					switch p.Get("type").String() {
					case "text", "input_text", "output_text":
						text(at+".text", p.Get("text"))
					}
				}
			}
			return err == nil
		})
	}
	text("instructions", root.Get("instructions"))
	for _, key := range []string{"input", "messages"} {
		v := root.Get(key)
		if !v.IsArray() {
			if key == "input" {
				text(key, v)
			}
			continue
		}
		v.ForEach(func(i, item ojson.Result) bool {
			if !strings.Contains(item.Raw, marker) {
				return true
			}
			path := key + "." + strconv.Itoa(int(i.Int()))
			switch item.Get("type").String() {
			case "", "message":
				parts(path+".content", item.Get("content"))
			case "custom_tool_call_output", "function_call_output":
				parts(path+".output", item.Get("output"))
			}
			return err == nil
		})
	}
	if doc == nil || err != nil {
		return body, err
	}
	return doc.Bytes(), nil
}
