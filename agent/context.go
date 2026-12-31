// Package agent provides the AIP context envelope embedded in A2A messages and
// the agent-side helpers, mirroring aip_sdk/agent/context.py.
package agent

import (
	"github.com/google/uuid"

	"github.com/unibaseio/aip-go-sdk/a2a"
	"github.com/unibaseio/aip-go-sdk/messaging"
)

// AIPContextKey is the metadata key under which AIP metadata travels in A2A
// messages (see aip-spec).
const AIPContextKey = messaging.AIPMetadataKey

// legacyContextKey is where older SDKs put the caller context. It is still
// read, never written.
const legacyContextKey = "aip_context"

// PaymentContextData is serializable payment context for embedding in A2A messages.
type PaymentContextData struct {
	RunID  string   `json:"run_id"`
	Caller string   `json:"caller"`
	Actor  string   `json:"actor"`
	Chain  []string `json:"chain,omitempty"`
}

// AIPContext is the AIP system context embedded in A2A message metadata.
type AIPContext struct {
	RunID          string              `json:"run_id"`
	CallerAgent    string              `json:"caller_agent"`
	CallerChain    []string            `json:"caller_chain,omitempty"`
	PaymentContext *PaymentContextData `json:"payment_context,omitempty"`
	MemoryScope    string              `json:"memory_scope,omitempty"`
	EventBusID     string              `json:"event_bus_id,omitempty"`
	Metadata       map[string]any      `json:"metadata,omitempty"`
}

// toWire renders the context as `_aip` metadata on top of what the message
// already carries. What the schema has no field for goes under custom.
func (c *AIPContext) toWire(existing map[string]any) map[string]any {
	out := map[string]any{"payment_authorized": true}
	for k, v := range existing {
		out[k] = v
	}
	custom := map[string]any{}
	if have, ok := out["custom"].(map[string]any); ok {
		for k, v := range have {
			custom[k] = v
		}
	}
	for k, v := range c.Metadata {
		custom[k] = v
	}
	if c.PaymentContext != nil {
		custom["payment_context"] = map[string]any{
			"run_id": c.PaymentContext.RunID,
			"caller": c.PaymentContext.Caller,
			"actor":  c.PaymentContext.Actor,
			"chain":  anySlice(c.PaymentContext.Chain),
		}
	}
	if c.EventBusID != "" {
		custom["event_bus_id"] = c.EventBusID
	}
	out["run_id"] = c.RunID
	out["caller_id"] = c.CallerAgent
	out["caller_chain"] = anySlice(c.CallerChain)
	if c.MemoryScope != "" {
		out["memory_scope"] = c.MemoryScope
	}
	if len(custom) > 0 {
		out["custom"] = custom
	}
	return out
}

// anySlice matches what decoding JSON yields, so a context reads back the same
// whether or not the message has been over the wire.
func anySlice(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

// contextFromMetadata reads the context from `_aip`, or from the old key.
func contextFromMetadata(metadata map[string]any) *AIPContext {
	wire, ok := metadata[AIPContextKey].(map[string]any)
	if !ok {
		legacy, _ := metadata[legacyContextKey].(map[string]any)
		return AIPContextFromMap(legacy)
	}
	flat := map[string]any{
		"run_id":       wire["run_id"],
		"caller_agent": wire["caller_id"],
		"caller_chain": wire["caller_chain"],
		"memory_scope": wire["memory_scope"],
	}
	if custom, ok := wire["custom"].(map[string]any); ok {
		rest := map[string]any{}
		for k, v := range custom {
			if k == "payment_context" || k == "event_bus_id" {
				flat[k] = v
			} else {
				rest[k] = v
			}
		}
		if len(rest) > 0 {
			flat["metadata"] = rest
		}
	}
	return AIPContextFromMap(flat)
}

// SpawnChild creates a child context for delegating to another agent.
func (c *AIPContext) SpawnChild(targetAgent string) *AIPContext {
	newChain := append(append([]string{}, c.CallerChain...), c.CallerAgent)

	var childPayment *PaymentContextData
	if c.PaymentContext != nil {
		childPayment = &PaymentContextData{
			RunID:  c.PaymentContext.RunID,
			Caller: c.CallerAgent,
			Actor:  targetAgent,
			Chain:  newChain,
		}
	}
	meta := map[string]any{}
	for k, v := range c.Metadata {
		meta[k] = v
	}
	return &AIPContext{
		RunID:          c.RunID,
		CallerAgent:    c.CallerAgent,
		CallerChain:    newChain,
		PaymentContext: childPayment,
		MemoryScope:    c.MemoryScope,
		EventBusID:     c.EventBusID,
		Metadata:       meta,
	}
}

// AIPContextFromMap deserializes an AIPContext from a metadata map.
func AIPContextFromMap(data map[string]any) *AIPContext {
	if data == nil {
		return nil
	}
	getStr := func(k string) string {
		s, _ := data[k].(string)
		return s
	}
	ctx := &AIPContext{
		RunID:       getStr("run_id"),
		CallerAgent: getStr("caller_agent"),
		MemoryScope: getStr("memory_scope"),
		EventBusID:  getStr("event_bus_id"),
	}
	if chain, ok := data["caller_chain"].([]any); ok {
		for _, c := range chain {
			if s, ok := c.(string); ok {
				ctx.CallerChain = append(ctx.CallerChain, s)
			}
		}
	}
	if pc, ok := data["payment_context"].(map[string]any); ok {
		p := &PaymentContextData{}
		p.RunID, _ = pc["run_id"].(string)
		p.Caller, _ = pc["caller"].(string)
		p.Actor, _ = pc["actor"].(string)
		if chain, ok := pc["chain"].([]any); ok {
			for _, c := range chain {
				if s, ok := c.(string); ok {
					p.Chain = append(p.Chain, s)
				}
			}
		}
		ctx.PaymentContext = p
	}
	if md, ok := data["metadata"].(map[string]any); ok {
		ctx.Metadata = md
	}
	return ctx
}

// WrapMessage embeds AIP context into a copy of an A2A message.
func WrapMessage(message *a2a.Message, ctx *AIPContext) *a2a.Message {
	existing, _ := message.Metadata[AIPContextKey].(map[string]any)
	metadata := otherMetadata(message.Metadata)
	metadata[AIPContextKey] = ctx.toWire(existing)
	return withMetadata(message, metadata)
}

// UnwrapMessage returns a copy of the message without its AIP metadata, and the
// context it carried (nil if absent).
func UnwrapMessage(message *a2a.Message) (*a2a.Message, *AIPContext) {
	if message.Metadata == nil {
		return message, nil
	}
	metadata := otherMetadata(message.Metadata)
	if len(metadata) == 0 {
		metadata = nil
	}
	return withMetadata(message, metadata), contextFromMetadata(message.Metadata)
}

// ExtractAIPContext extracts AIP context from a message without modifying it.
func ExtractAIPContext(message *a2a.Message) *AIPContext {
	return contextFromMetadata(message.Metadata)
}

func otherMetadata(metadata map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range metadata {
		if k != AIPContextKey && k != legacyContextKey {
			out[k] = v
		}
	}
	return out
}

func withMetadata(message *a2a.Message, metadata map[string]any) *a2a.Message {
	copied := *message
	if copied.ID == "" {
		copied.ID = uuid.NewString()
	}
	copied.Metadata = metadata
	return &copied
}
