package agent

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/unibaseio/aip-go-sdk/a2a"
	"github.com/unibaseio/aip-go-sdk/messaging"
)

func overTheWire(t *testing.T, m *a2a.Message) *a2a.Message {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var out a2a.Message
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return &out
}

func TestContextTravelsAsAIPMetadata(t *testing.T) {
	ctx := &AIPContext{
		RunID: "run-1", CallerAgent: "agent:a", CallerChain: []string{"user:0x1"},
		PaymentContext: &PaymentContextData{RunID: "run-1", Caller: "agent:a", Actor: "agent:b", Chain: []string{"agent:a"}},
		EventBusID:     "bus", Metadata: map[string]any{"k": "v"},
	}
	msg := a2a.NewMessage(a2a.RoleUser, "m1", "hi")
	msg.ContextID = "ctx-1"
	msg.Metadata = map[string]any{"mine": "kept", "_aip": map[string]any{"run_id": "old", "conversation_id": "conv-1"}}

	sent := overTheWire(t, WrapMessage(msg, ctx))
	if _, legacy := sent.Metadata["aip_context"]; legacy {
		t.Fatal("still writes aip_context")
	}
	if sent.ContextID != "ctx-1" || sent.Metadata["mine"] != "kept" {
		t.Fatalf("message fields lost: %+v", sent)
	}
	meta := messaging.GetAIPMetadata(sent)
	if meta == nil || meta.RunID != "run-1" || meta.CallerID != "agent:a" || meta.ConversationID != "conv-1" {
		t.Fatalf("not readable as _aip metadata: %+v", meta)
	}
	clean, got := UnwrapMessage(sent)
	if !reflect.DeepEqual(got, ctx) {
		t.Fatalf("round trip:\n got %+v\nwant %+v", got, ctx)
	}
	if !reflect.DeepEqual(clean.Metadata, map[string]any{"mine": "kept"}) {
		t.Fatalf("leftover metadata: %v", clean.Metadata)
	}
}

func TestReadsContextFromOlderSDKs(t *testing.T) {
	msg := a2a.NewMessage(a2a.RoleUser, "m1", "hi")
	msg.Metadata = map[string]any{"aip_context": map[string]any{"run_id": "r", "caller_agent": "a", "caller_chain": []any{"u"}}}
	got := ExtractAIPContext(msg)
	if got == nil || got.RunID != "r" || got.CallerAgent != "a" || len(got.CallerChain) != 1 {
		t.Fatalf("got %+v", got)
	}
}
