package test

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"strings"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/json"
)

// Deterministic mixed long-context fixtures for the Responses conversion
// benchmarks. Every generator uses a fixed seed so the request bytes, the
// upstream stream and therefore the converted output are reproducible.

const perfFinalUserSentinel = "perf-final-user-turn-sentinel"

type perfFixtureSize struct {
	Name  string
	Turns int
	// ImageSide controls the edge length of generated noise images.
	ImageSide int
	// PDFPages controls the number of text pages in generated PDF documents.
	PDFPages int
	// ToolOutputBytes is the size of each textual tool result.
	ToolOutputBytes int
}

var perfFixtureSizes = []perfFixtureSize{
	{Name: "M", Turns: 12, ImageSide: 128, PDFPages: 6, ToolOutputBytes: 6 << 10},
	{Name: "L", Turns: 48, ImageSide: 192, PDFPages: 12, ToolOutputBytes: 12 << 10},
}

var perfWords = strings.Fields(`the gateway converts every request into the upstream wire format while
preserving tool pairing reasoning state cache hints and multimodal attachments so that streaming
deltas arrive in order with stable identifiers usage accounting and terminal events for each turn
func struct return error context buffer slice map channel goroutine interface package import`)

func perfText(rng *rand.Rand, size int) string {
	var b strings.Builder
	b.Grow(size + 16)
	for b.Len() < size {
		if b.Len() > 0 {
			if rng.IntN(14) == 0 {
				b.WriteString(".\n")
			} else {
				b.WriteByte(' ')
			}
		}
		b.WriteString(perfWords[rng.IntN(len(perfWords))])
	}
	return b.String()
}

func perfCode(rng *rand.Rand, size int) string {
	var b strings.Builder
	b.Grow(size + 64)
	for line := 1; b.Len() < size; line++ {
		fmt.Fprintf(&b, "%4d\tfunc handler%d(ctx context.Context, req *Request) (*Response, error) { // %s \"quoted\" \\ tab\t\n", line, rng.IntN(1000), perfWords[rng.IntN(len(perfWords))])
	}
	return b.String()
}

func perfNoiseImage(rng *rand.Rand, side int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, side, side))
	for y := 0; y < side; y++ {
		for x := 0; x < side; x++ {
			v := uint8(rng.IntN(256))
			img.SetNRGBA(x, y, color.NRGBA{R: v, G: uint8(x * 255 / side), B: uint8(y * 255 / side), A: 255})
		}
	}
	return img
}

func perfPNGDataURL(rng *rand.Rand, side int) string {
	var buf bytes.Buffer
	if err := png.Encode(&buf, perfNoiseImage(rng, side)); err != nil {
		panic(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func perfJPEGDataURL(rng *rand.Rand, side int) string {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, perfNoiseImage(rng, side), &jpeg.Options{Quality: 85}); err != nil {
		panic(err)
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

// perfPDF builds a small but structurally valid PDF with one text page per page count.
func perfPDF(rng *rand.Rand, pages int) []byte {
	var out bytes.Buffer
	offsets := []int{}
	write := func(format string, args ...any) { fmt.Fprintf(&out, format, args...) }
	write("%%PDF-1.4\n%%\xe2\xe3\xcf\xd3\n")
	objects := 3 + pages*2
	obj := func(n int, body string) {
		for len(offsets) < n {
			offsets = append(offsets, 0)
		}
		offsets[n-1] = out.Len()
		write("%d 0 obj\n%s\nendobj\n", n, body)
	}
	kids := make([]string, 0, pages)
	for p := 0; p < pages; p++ {
		kids = append(kids, fmt.Sprintf("%d 0 R", 4+p*2))
	}
	obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	obj(2, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), pages))
	obj(3, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	for p := 0; p < pages; p++ {
		var stream strings.Builder
		stream.WriteString("BT /F1 10 Tf 40 800 Td 12 TL\n")
		for line := 0; line < 60; line++ {
			fmt.Fprintf(&stream, "(%s) Tj T*\n", perfText(rng, 80))
		}
		stream.WriteString("ET")
		obj(4+p*2, fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 5+p*2))
		obj(5+p*2, fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", stream.Len(), stream.String()))
	}
	xref := out.Len()
	write("xref\n0 %d\n0000000000 65535 f \n", objects+1)
	for _, offset := range offsets {
		write("%010d 00000 n \n", offset)
	}
	write("trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", objects+1, xref)
	return out.Bytes()
}

func perfPDFDataURL(rng *rand.Rand, pages int) string {
	return "data:application/pdf;base64," + base64.StdEncoding.EncodeToString(perfPDF(rng, pages))
}

func perfOpaqueBlob(rng *rand.Rand, size int) string {
	raw := make([]byte, size)
	for i := range raw {
		raw[i] = byte(rng.IntN(256))
	}
	return base64.StdEncoding.EncodeToString(raw)
}

var perfToolNames = []string{
	"read_file", "write_file", "list_dir", "grep", "glob", "shell", "git_status", "git_diff",
	"run_tests", "web_fetch", "search_docs", "open_url", "screenshot", "ask_user", "update_plan", "view_image",
}

func perfToolSchema(rng *rand.Rand, name string) obj {
	props := map[string]any{}
	required := []string{}
	for i := 0; i < 6; i++ {
		key := fmt.Sprintf("%s_arg_%d", name, i)
		switch i % 3 {
		case 0:
			props[key] = o("type", "string", "description", perfText(rng, 120))
			required = append(required, key)
		case 1:
			props[key] = o("type", "integer", "minimum", 0, "description", perfText(rng, 60))
		default:
			props[key] = o("type", "array", "items", o("type", "object", "properties", o("path", o("type", "string"), "line", o("type", "integer")), "required", []string{"path"}))
		}
	}
	return o("type", "object", "properties", props, "required", required, "additionalProperties", false)
}

func perfFunctionTools(rng *rand.Rand) []any {
	tools := make([]any, 0, len(perfToolNames)+2)
	for _, name := range perfToolNames {
		tools = append(tools, o(
			"type", "function",
			"name", name,
			"description", perfText(rng, 600),
			"strict", false,
			"parameters", perfToolSchema(rng, name),
		))
	}
	tools = append(tools, o(
		"type", "custom",
		"name", "apply_patch",
		"description", "Use the apply_patch tool to edit files. "+perfText(rng, 400),
		"format", o("type", "grammar", "syntax", "lark", "definition", "start: begin_patch hunk+ end_patch\nbegin_patch: \"*** Begin Patch\" LF\nend_patch: \"*** End Patch\" LF?\n"+perfText(rng, 300)),
	))
	return tools
}

// buildPerfResponsesRequest builds an OpenAI Responses request carrying a long
// multi-turn agent history with tool calls, tool outputs, images and documents.
// When lite is true the tools are declared the way Codex CLI Responses Lite
// sends them: an additional_tools input item holding a "functions" namespace.
func buildPerfResponsesRequest(model string, size perfFixtureSize, lite bool) []byte {
	rng := rand.New(rand.NewPCG(20261211, uint64(size.Turns)))
	tools := perfFunctionTools(rng)
	input := make([]any, 0, size.Turns*8+4)
	if lite {
		input = append(input, o(
			"type", "additional_tools",
			"role", "developer",
			"tools", []any{o(
				"type", "namespace",
				"name", "functions",
				"description", "",
				"tools", tools,
			)},
		))
	}
	input = append(input, o(
		"type", "message", "role", "developer",
		"content", []any{o("type", "input_text", "text", "<permissions instructions>\n"+perfText(rng, 2048)+"\n</permissions instructions>")},
	))
	input = append(input, o(
		"type", "message", "role", "user",
		"content", []any{o("type", "input_text", "text", "<environment_context>\n  <cwd>/workspace/project</cwd>\n  <shell>bash</shell>\n"+perfText(rng, 1024)+"\n</environment_context>")},
	))
	for turn := 0; turn < size.Turns; turn++ {
		content := []any{o("type", "input_text", "text", fmt.Sprintf("Turn %d request: %s", turn, perfText(rng, 1500)))}
		if turn%4 == 0 {
			content = append(content, o("type", "input_image", "image_url", perfPNGDataURL(rng, size.ImageSide), "detail", "auto"))
		}
		if turn%5 == 2 {
			content = append(content, o("type", "input_image", "image_url", fmt.Sprintf("https://assets.example.com/screens/%d.png", turn), "detail", "high"))
		}
		if turn%6 == 1 {
			content = append(content, o("type", "input_file", "filename", fmt.Sprintf("spec-%d.pdf", turn), "file_data", perfPDFDataURL(rng, size.PDFPages)))
		}
		if turn%9 == 4 {
			content = append(content, o("type", "input_file", "file_url", fmt.Sprintf("https://assets.example.com/docs/%d.pdf", turn)))
		}
		input = append(input, o("type", "message", "role", "user", "content", content))

		input = append(input, o(
			"type", "reasoning",
			"id", fmt.Sprintf("rs_%04d", turn),
			"summary", []any{o("type", "summary_text", "text", "**Planning** "+perfText(rng, 300))},
			"encrypted_content", "gAAAAA"+perfOpaqueBlob(rng, 1536),
		))

		calls := 1 + turn%3
		for c := 0; c < calls; c++ {
			callID := fmt.Sprintf("call_%04d_%d", turn, c)
			name := perfToolNames[(turn*3+c)%len(perfToolNames)]
			args, _ := json.Marshal(o(name+"_arg_0", perfText(rng, 160), "path", fmt.Sprintf("src/pkg%d/file%d.go", turn, c), "line", turn*10))
			call := o("type", "function_call", "name", name)
			if lite {
				call = append(call, "namespace", "functions")
			}
			call = append(call, "arguments", string(args), "call_id", callID)
			input = append(input, call)
			if name == "screenshot" || name == "view_image" {
				input = append(input, o(
					"type", "function_call_output", "call_id", callID,
					"output", []any{
						o("type", "input_text", "text", "Screenshot captured: "+perfText(rng, 200)),
						o("type", "input_image", "image_url", perfJPEGDataURL(rng, size.ImageSide)),
					},
				))
				continue
			}
			input = append(input, o("type", "function_call_output", "call_id", callID, "output", perfCode(rng, size.ToolOutputBytes)))
		}
		if turn%3 == 2 {
			callID := fmt.Sprintf("call_patch_%04d", turn)
			input = append(input, o("type", "custom_tool_call", "call_id", callID, "name", "apply_patch", "input", "*** Begin Patch\n*** Update File: src/main.go\n@@\n-"+perfText(rng, 200)+"\n+"+perfText(rng, 200)+"\n*** End Patch\n"))
			input = append(input, o("type", "custom_tool_call_output", "call_id", callID, "output", "Success. Updated the following files:\nM src/main.go\n"))
		}
		input = append(input, o(
			"type", "message", "role", "assistant",
			"content", []any{o("type", "output_text", "text", perfText(rng, 900), "annotations", []any{})},
		))
	}
	input = append(input, o(
		"type", "message", "role", "user",
		"content", []any{o("type", "input_text", "text", perfFinalUserSentinel+" "+perfText(rng, 400))},
	))

	// Field order follows the Codex CLI request struct.
	request := o(
		"model", model,
		"instructions", "You are a coding agent running in a terminal.\n"+perfText(rng, 6144),
		"input", input,
	)
	if lite {
		request = append(request, "tools", []any{})
	} else {
		request = append(request, "tools", tools)
	}
	request = append(request,
		"tool_choice", "auto",
		"parallel_tool_calls", true,
		"reasoning", o("effort", "high", "summary", "auto"),
		"store", false,
		"stream", true,
		"include", []any{"reasoning.encrypted_content"},
		"prompt_cache_key", "0198f2a4-4c2b-7c1e-9d3a-perf-session",
		"text", o("verbosity", "medium"),
	)
	if lite {
		request = append(request, "client_metadata", o("ws_request_header_x_openai_internal_codex_responses_lite", "true"))
	} else {
		request = append(request, "max_output_tokens", 32000)
	}
	raw, err := json.Marshal(request)
	if err != nil {
		panic(err)
	}
	return raw
}

// obj is an insertion-ordered JSON object. Real clients and upstreams emit
// "type" first and keep their own struct field order, which matters for
// member lookups that scan objects; Go maps would sort keys instead.
type obj []any

func o(kv ...any) obj { return obj(kv) }

func (m obj) MarshalJSON() ([]byte, error) {
	buf := []byte{'{'}
	for i := 0; i+1 < len(m); i += 2 {
		if i > 0 {
			buf = append(buf, ',')
		}
		key, err := json.Marshal(m[i])
		if err != nil {
			return nil, err
		}
		value, err := json.Marshal(m[i+1])
		if err != nil {
			return nil, err
		}
		buf = append(buf, key...)
		buf = append(buf, ':')
		buf = append(buf, value...)
	}
	return append(buf, '}'), nil
}

// perfSSE writes one SSE frame with an event line, like the real upstreams.
func perfSSE(b *strings.Builder, event string, payload obj) {
	raw, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	b.WriteString("event: ")
	b.WriteString(event)
	b.WriteString("\ndata: ")
	b.Write(raw)
	b.WriteString("\n\n")
}

func perfChunks(rng *rand.Rand, total, chunkMin, chunkMax int) []string {
	text := perfText(rng, total)
	out := []string{}
	for len(text) > 0 {
		n := chunkMin + rng.IntN(chunkMax-chunkMin+1)
		if n > len(text) {
			n = len(text)
		}
		out = append(out, text[:n])
		text = text[n:]
	}
	return out
}

// buildPerfCodexStream builds a Codex /responses SSE stream with a reasoning
// summary, a long assistant message and two function calls.
func buildPerfCodexStream(model string) []byte {
	rng := rand.New(rand.NewPCG(7, 11))
	var b strings.Builder
	respID := "resp_perf_0001"
	base := o("id", respID, "object", "response", "created_at", 1765440000, "status", "in_progress", "model", model, "output", []any{})
	perfSSE(&b, "response.created", o("type", "response.created", "sequence_number", 0, "response", base))
	perfSSE(&b, "response.in_progress", o("type", "response.in_progress", "sequence_number", 1, "response", base))
	seq := 2
	next := func() int { seq++; return seq - 1 }
	output := []any{}

	reasoningID := "rs_perf_out"
	perfSSE(&b, "response.output_item.added", o("type", "response.output_item.added", "sequence_number", next(), "output_index", 0, "item", o("id", reasoningID, "type", "reasoning", "summary", []any{})))
	perfSSE(&b, "response.reasoning_summary_part.added", o("type", "response.reasoning_summary_part.added", "sequence_number", next(), "item_id", reasoningID, "output_index", 0, "summary_index", 0, "part", o("type", "summary_text", "text", "")))
	var summary strings.Builder
	for _, delta := range perfChunks(rng, 1600, 8, 24) {
		summary.WriteString(delta)
		perfSSE(&b, "response.reasoning_summary_text.delta", o("type", "response.reasoning_summary_text.delta", "sequence_number", next(), "item_id", reasoningID, "output_index", 0, "summary_index", 0, "delta", delta, "obfuscation", "x7Qp"))
	}
	perfSSE(&b, "response.reasoning_summary_text.done", o("type", "response.reasoning_summary_text.done", "sequence_number", next(), "item_id", reasoningID, "output_index", 0, "summary_index", 0, "text", summary.String()))
	perfSSE(&b, "response.reasoning_summary_part.done", o("type", "response.reasoning_summary_part.done", "sequence_number", next(), "item_id", reasoningID, "output_index", 0, "summary_index", 0, "part", o("type", "summary_text", "text", summary.String())))
	reasoningItem := o("id", reasoningID, "type", "reasoning", "summary", []any{o("type", "summary_text", "text", summary.String())}, "encrypted_content", "gAAAAA"+perfOpaqueBlob(rng, 6144))
	perfSSE(&b, "response.output_item.done", o("type", "response.output_item.done", "sequence_number", next(), "output_index", 0, "item", reasoningItem))
	output = append(output, reasoningItem)

	msgID := "msg_perf_out"
	perfSSE(&b, "response.output_item.added", o("type", "response.output_item.added", "sequence_number", next(), "output_index", 1, "item", o("id", msgID, "type", "message", "status", "in_progress", "role", "assistant", "content", []any{})))
	perfSSE(&b, "response.content_part.added", o("type", "response.content_part.added", "sequence_number", next(), "item_id", msgID, "output_index", 1, "content_index", 0, "part", o("type", "output_text", "text", "", "annotations", []any{})))
	var text strings.Builder
	for _, delta := range perfChunks(rng, 6000, 6, 18) {
		text.WriteString(delta)
		perfSSE(&b, "response.output_text.delta", o("type", "response.output_text.delta", "sequence_number", next(), "item_id", msgID, "output_index", 1, "content_index", 0, "delta", delta, "logprobs", []any{}, "obfuscation", "Zq1"))
	}
	perfSSE(&b, "response.output_text.done", o("type", "response.output_text.done", "sequence_number", next(), "item_id", msgID, "output_index", 1, "content_index", 0, "text", text.String(), "logprobs", []any{}))
	part := o("type", "output_text", "text", text.String(), "annotations", []any{}, "logprobs", []any{})
	perfSSE(&b, "response.content_part.done", o("type", "response.content_part.done", "sequence_number", next(), "item_id", msgID, "output_index", 1, "content_index", 0, "part", part))
	msgItem := o("id", msgID, "type", "message", "status", "completed", "role", "assistant", "content", []any{part})
	perfSSE(&b, "response.output_item.done", o("type", "response.output_item.done", "sequence_number", next(), "output_index", 1, "item", msgItem))
	output = append(output, msgItem)

	for c := 0; c < 2; c++ {
		idx := 2 + c
		fcID := fmt.Sprintf("fc_perf_%d", c)
		callID := fmt.Sprintf("call_perf_out_%d", c)
		name := perfToolNames[c+1]
		perfSSE(&b, "response.output_item.added", o("type", "response.output_item.added", "sequence_number", next(), "output_index", idx, "item", o("id", fcID, "type", "function_call", "status", "in_progress", "arguments", "", "call_id", callID, "name", name, "namespace", "functions")))
		args, _ := json.Marshal(o("path", "src/handlers/responses.go", "content", perfCode(rng, 1500)))
		argText := string(args)
		for pos := 0; pos < len(argText); {
			n := 12 + rng.IntN(20)
			if pos+n > len(argText) {
				n = len(argText) - pos
			}
			perfSSE(&b, "response.function_call_arguments.delta", o("type", "response.function_call_arguments.delta", "sequence_number", next(), "item_id", fcID, "output_index", idx, "delta", argText[pos:pos+n], "obfuscation", "a"))
			pos += n
		}
		perfSSE(&b, "response.function_call_arguments.done", o("type", "response.function_call_arguments.done", "sequence_number", next(), "item_id", fcID, "output_index", idx, "arguments", argText))
		fcItem := o("id", fcID, "type", "function_call", "status", "completed", "arguments", argText, "call_id", callID, "name", name, "namespace", "functions")
		perfSSE(&b, "response.output_item.done", o("type", "response.output_item.done", "sequence_number", next(), "output_index", idx, "item", fcItem))
		output = append(output, fcItem)
	}

	completed := o("id", respID, "object", "response", "created_at", 1765440000, "status", "completed", "model", model, "output", output,
		"usage", o("input_tokens", 182000, "input_tokens_details", o("cached_tokens", 176000), "output_tokens", 4200, "output_tokens_details", o("reasoning_tokens", 1800), "total_tokens", 186200))
	perfSSE(&b, "response.completed", o("type", "response.completed", "sequence_number", next(), "response", completed))
	return []byte(b.String())
}

// buildPerfClaudeStream builds an Anthropic Messages SSE stream with a thinking
// block, a long text block and two tool_use blocks.
func buildPerfClaudeStream(model string) []byte {
	rng := rand.New(rand.NewPCG(13, 17))
	var b strings.Builder
	perfSSE(&b, "message_start", o("type", "message_start", "message", o("id", "msg_perf_0001", "type", "message", "role", "assistant", "model", model, "content", []any{}, "stop_reason", nil, "stop_sequence", nil,
		"usage", o("input_tokens", 2400, "cache_creation_input_tokens", 3600, "cache_read_input_tokens", 176000, "output_tokens", 1, "service_tier", "standard"))))
	perfSSE(&b, "content_block_start", o("type", "content_block_start", "index", 0, "content_block", o("type", "thinking", "thinking", "", "signature", "")))
	for _, delta := range perfChunks(rng, 1600, 8, 24) {
		perfSSE(&b, "content_block_delta", o("type", "content_block_delta", "index", 0, "delta", o("type", "thinking_delta", "thinking", delta)))
	}
	perfSSE(&b, "content_block_delta", o("type", "content_block_delta", "index", 0, "delta", o("type", "signature_delta", "signature", "Ep"+perfOpaqueBlob(rng, 3072))))
	perfSSE(&b, "content_block_stop", o("type", "content_block_stop", "index", 0))
	perfSSE(&b, "content_block_start", o("type", "content_block_start", "index", 1, "content_block", o("type", "text", "text", "")))
	for _, delta := range perfChunks(rng, 6000, 6, 18) {
		perfSSE(&b, "content_block_delta", o("type", "content_block_delta", "index", 1, "delta", o("type", "text_delta", "text", delta)))
	}
	perfSSE(&b, "content_block_stop", o("type", "content_block_stop", "index", 1))
	for c := 0; c < 2; c++ {
		idx := 2 + c
		perfSSE(&b, "content_block_start", o("type", "content_block_start", "index", idx, "content_block", o("type", "tool_use", "id", fmt.Sprintf("toolu_perf_%d", c), "name", perfToolNames[c+1], "input", map[string]any{})))
		args, _ := json.Marshal(o("path", "src/handlers/responses.go", "content", perfCode(rng, 1500)))
		argText := string(args)
		for pos := 0; pos < len(argText); {
			n := 12 + rng.IntN(20)
			if pos+n > len(argText) {
				n = len(argText) - pos
			}
			perfSSE(&b, "content_block_delta", o("type", "content_block_delta", "index", idx, "delta", o("type", "input_json_delta", "partial_json", argText[pos:pos+n])))
			pos += n
		}
		perfSSE(&b, "content_block_stop", o("type", "content_block_stop", "index", idx))
	}
	perfSSE(&b, "message_delta", o("type", "message_delta", "delta", o("stop_reason", "tool_use", "stop_sequence", nil), "usage", o("output_tokens", 4200)))
	perfSSE(&b, "message_stop", o("type", "message_stop"))
	return []byte(b.String())
}
