package executor

import (
	"strconv"
	"testing"

	"github.com/MoeForge/moego/ojson"
)

func TestStripClientToolOutputIDs(t *testing.T) {
	body := []byte(`{"input":[{"type":"message","id":"msg_1","role":"user","content":"hi"},{"type":"custom_tool_call","id":"ctc_1","call_id":"call_a","name":"exec","input":"x"},{"type":"custom_tool_call_output","id":"ctco_01a2653a-1227-7102-8811-b953c5ca3432","call_id":"call_a","output":[{"type":"input_text","text":"ok"}]},{"type":"function_call","id":"fc_1","call_id":"call_b","name":"f","arguments":"{}"},{"type":"function_call_output","id":"fco_01a2653a-ff3e","call_id":"call_b","output":"ok"},{"type":"reasoning","id":"rs_1","summary":[]}]}`)
	doc := ojson.NewDoc(body)
	if !stripClientToolOutputIDsDoc(doc) {
		t.Fatal("expected tool output IDs to be removed")
	}
	out := doc.Bytes()
	for i, want := range []string{"msg_1", "ctc_1", "", "fc_1", "", "rs_1"} {
		if got := ojson.GetBytes(out, "input."+strconv.Itoa(i)+".id").String(); got != want {
			t.Fatalf("input[%d].id = %q, want %q: %s", i, got, want, out)
		}
	}
	for _, path := range []string{"input.2.call_id", "input.4.call_id"} {
		if !ojson.GetBytes(out, path).Exists() {
			t.Fatalf("%s removed: %s", path, out)
		}
	}
	if ojson.GetBytes(out, "input.2.output.0.text").String() != "ok" {
		t.Fatalf("custom tool output content changed: %s", out)
	}
	if stripClientToolOutputIDsDoc(ojson.NewDoc(out)) {
		t.Fatal("second pass must be a no-op")
	}
}
