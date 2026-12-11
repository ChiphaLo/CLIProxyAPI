package auth

import (
	"strings"
	"testing"
)

func TestCompletionFlagsMayMatterNeverHidesAMarker(t *testing.T) {
	payloads := []string{
		`{"type":"response.output_text.delta","sequence_number":7,"item_id":"msg_1","output_index":0,"content_index":0,"delta":"he said \"done\" {}","logprobs":[]}`,
		`{"type":"response.function_call_arguments.delta","delta":"{\"a\":[1,2,{\"b\":\"}\"}]}","item_id":"fc_1"}`,
		`{"type":"response.reasoning_summary_text.delta","delta":"x\\","summary_index":0}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"hi"}}`,
		`{"type":"response.output_item.added","item":{"type":"message","status":"in_progress"}}`,
		`{"type":"response.completed","response":{"status":"completed"}}`,
		`{"type":"response.completed"}`,
		`{"type":" response.completed"}`,
		`{"type":"response.done","response":{"status":"incomplete"}}`,
		`{"type":"response.incomplete"}`,
		`{"type":"response.failed","response":{"error":{"message":"x"}}}`,
		`{"type":"error","message":"boom"}`,
		`{"type":"message_stop"}`,
		`{"type":"message_delta","delta":{"stop_reason":"max_tokens"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`,
		`{"type":"interaction.completed","interaction":{"status":"completed"}}`,
		`{"event_type":"finish","finish_reason":"length"}`,
		`{"object":"interaction","status":"completed"}`,
		`{"choices":[{"finish_reason":"stop"}]}`,
		`{"candidates":[{"finishReason":"MAX_TOKENS"}]}`,
		`{"status":"failed"}`,
		`{"error":{"message":"x"}}`,
		`{"error":null,"type":"response.output_text.delta"}`,
		`{"incomplete_details":{"reason":"max_output_tokens"}}`,
		`{"type":"response.completed"}`,
		`{"type":"response.output_text.delta","type":"response.completed"}`,
		`{"type":"response.output_text.delta","delta":"a","response":{"status":"incomplete"}}`,
		`{"type":"response.completed\u0000"}`,
		`{"type":"response.completed"}`,
		`{"type":1,"status":"incomplete"}`,
		`{"type":"interaction.incomplete"}`,
		`{"type":"finish","status":"failed"}`,
		`{}`,
		`{"type":"response.output_text.delta","delta":"unterminated`,
		`{"type":"response.output_text.delta" "delta":"x"}`,
		`{"type":"response.output_text.delta","n":-1.5e3,"ok":true,"no":false,"z":null}`,
		`  {"type" : "response.in_progress" , "sequence_number" : 1 }  `,
	}
	for _, payload := range payloads {
		for _, includeInteractions := range []bool{true, false} {
			gotCompleted, gotIncomplete := jsonObjectCompletionFlagsWithInteractions([]byte(payload), includeInteractions)
			wantCompleted, wantIncomplete := decodedJSONObjectCompletionFlags([]byte(payload), includeInteractions)
			if gotCompleted != wantCompleted || gotIncomplete != wantIncomplete {
				t.Fatalf("payload %s interactions=%v: got (%v,%v), want (%v,%v)", payload, includeInteractions, gotCompleted, gotIncomplete, wantCompleted, wantIncomplete)
			}
		}
	}
	skipped := 0
	for _, payload := range payloads {
		if !completionFlagsMayMatter([]byte(payload)) {
			skipped++
		}
	}
	if skipped < 6 {
		t.Fatalf("fast path skipped only %d plain delta payloads", skipped)
	}
}

func TestStreamPayloadCompletionFlagsMultiLine(t *testing.T) {
	payload := strings.Join([]string{
		"event: response.output_text.delta",
		`data: {"type":"response.output_text.delta","delta":"x"}`,
		"",
		"event: response.completed",
		`data: {"type":"response.completed","response":{"status":"completed"}}`,
	}, "\n")
	completed, incomplete := streamPayloadCompletionFlags([]byte(payload))
	if !completed || incomplete {
		t.Fatalf("got (%v,%v), want (true,false)", completed, incomplete)
	}
}

func FuzzCompletionFlagsMayMatter(f *testing.F) {
	f.Add(`{"type":"response.output_text.delta","delta":"x"}`)
	f.Add(`{"type":"message_delta","delta":{"stop_reason":"max_tokens"}}`)
	f.Add(`{"a":{"b":["}",{"c":"\\\""}]},"type":"response.completed"}`)
	f.Fuzz(func(t *testing.T, payload string) {
		for _, includeInteractions := range []bool{true, false} {
			gotCompleted, gotIncomplete := jsonObjectCompletionFlagsWithInteractions([]byte(payload), includeInteractions)
			wantCompleted, wantIncomplete := decodedJSONObjectCompletionFlags([]byte(payload), includeInteractions)
			if gotCompleted != wantCompleted || gotIncomplete != wantIncomplete {
				t.Fatalf("payload %q interactions=%v: got (%v,%v), want (%v,%v)", payload, includeInteractions, gotCompleted, gotIncomplete, wantCompleted, wantIncomplete)
			}
		}
	})
}
