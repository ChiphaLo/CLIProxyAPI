package gateway

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/gin-gonic/gin"
	responses "github.com/router-for-me/CLIProxyAPI/v8/internal/translator/openai/openai/responses"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
)

func TestPromptNULFields(t *testing.T) {
	raw := []byte(`{"instructions":"a\u0000b","input":[{"role":"user","content":[{"type":"input_text","text":"中\u0000\\u0000\u0000"},{"type":"input_image","image_url":"data:image/png;base64,AA=="}]},{"type":"function_call","arguments":"x\u0000"},{"type":"function_call_output","output":"a\u0000b"},{"type":"reasoning","encrypted_content":"x\u0000"}],"messages":[{"role":"tool","content":"a\u0000b"}]}`)
	b, err := escapePromptNULs(raw)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"instructions": `a\u0000b`, "input.0.content.0.text": `中\u0000\u0000\u0000`, "input.0.content.1.image_url": "data:image/png;base64,AA==", "input.1.arguments": "x\x00", "input.2.output": `a\u0000b`, "input.3.encrypted_content": "x\x00", "messages.0.content": `a\u0000b`} {
		if got := ojson.GetBytes(b, path).String(); got != want {
			t.Fatalf("%s: got %q want %q", path, got, want)
		}
	}
	for _, unchanged := range [][]byte{b, []byte(`{"input":"hello"}`), []byte(`{"input":"\\u0000"}`)} {
		if got, err := escapePromptNULs(unchanged); err != nil || &got[0] != &unchanged[0] {
			t.Fatal("unexpected rewrite")
		}
	}
}
func TestPromptNULAdmission(t *testing.T) {
	const raw = `{"model":"tr/deepseek-v4.1-flash-1214-free","input":[{"type":"custom_tool_call","name":"exec","call_id":"call_1","input":"test"},{"type":"custom_tool_call_output","call_id":"call_1","output":[{"type":"input_text","text":"one"},{"type":"input_text","text":"two"},{"type":"input_text","text":"before\u0000after"}]}]}`
	engine := admissionEngine(t, func(c *gin.Context) {
		body, err := io.ReadAll(c.Request.Body)
		if err != nil || int64(len(body)) != c.Request.ContentLength {
			t.Fatal("bad body")
		}
		out, err := responses.ConvertOpenAIResponsesRequestToOpenAIChatCompletions("deepseek-v4.1-flash-1214-free", body, true)
		if err != nil {
			t.Fatal(err)
		}
		content := ojson.GetBytes(out, "messages.1.content").String()
		if strings.ContainsRune(content, 0) || !strings.Contains(content, `before\u0000after`) {
			t.Fatalf("bad translated content: %s", out)
		}
		c.Status(200)
	})
	engine.GET("/v1/responses", func(c *gin.Context) {
		ctx := c.Request.Context()
		hook := handlers.WebsocketAdmissionFromContext(ctx)
		_, body, _, err := hook.AdmitTurn(ctx, []byte(`{"type":"response.create","model":"tr/fixture","input":"A\u0000B"}`))
		if err != nil || ojson.GetBytes(body, "input").String() != `A\u0000B` {
			t.Fatalf("bad frame %s %v", body, err)
		}
		c.Status(200)
	})
	for _, method := range []string{"POST", "GET"} {
		req := httptest.NewRequest(method, "/v1/responses", strings.NewReader(raw))
		if method == "GET" {
			req.Header.Set("Upgrade", "websocket")
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("admission %d %s", w.Code, w.Body.String())
		}
	}
}
