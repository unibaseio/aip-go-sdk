package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/unibaseio/aip-go-sdk/types"
)

// TestMultiChainRegisterAndPoll verifies that a server configured with multiple
// ChainIDs registers once per chain (each returning a distinct chain-scoped
// agent ID) and then starts one gateway job-queue polling loop per chain.
func TestMultiChainRegisterAndPoll(t *testing.T) {
	var mu sync.Mutex
	registeredChains := map[int]bool{}
	polledAgents := map[string]bool{}

	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var reg map[string]any
		_ = json.Unmarshal(body, &reg)
		chainID := 0
		if f, ok := reg["chain_id"].(float64); ok {
			chainID = int(f)
		}
		mu.Lock()
		registeredChains[chainID] = true
		mu.Unlock()
		handle, _ := reg["handle"].(string)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"agent_id": strconv.Itoa(chainID) + ":reg:" + handle,
		})
	}))
	defer platform.Close()

	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/gateway/jobs/poll" {
			mu.Lock()
			polledAgents[r.URL.Query().Get("agent")] = true
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}")) // no job available
	}))
	defer gateway.Close()

	base := 0.0
	cfg := &RegistrationConfig{
		Handle:      "multi_robot",
		Name:        "Multi Robot",
		UserID:      "user:0xabc",
		PrivyToken:  "token",
		AIPEndpoint: platform.URL,
		GatewayURL:  gateway.URL,
		ViaGateway:  true,
		ChainIDs:    []int{97, 56, 8453},
		CostModel:   &types.CostModel{BaseCallFee: &base},
	}
	handler := CreateSimpleHandler(func(ctx context.Context, input string) (string, error) {
		return "ok", nil
	}, false)
	s := New(types.AgentCard{Name: "Multi Robot"}, handler, "127.0.0.1", 0, WithRegistration(cfg, true))

	ctx, cancel := context.WithCancel(context.Background())
	s.registerWithAIP(ctx)

	// All three chains registered, each with its own agent ID.
	s.mu.Lock()
	got := make([]string, 0, len(s.registrations))
	for _, r := range s.registrations {
		got = append(got, r.agentID)
	}
	s.mu.Unlock()
	sort.Strings(got)
	want := []string{"56:reg:multi_robot", "8453:reg:multi_robot", "97:reg:multi_robot"}
	if len(got) != len(want) {
		cancel()
		t.Fatalf("registrations = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			cancel()
			t.Fatalf("registrations = %v, want %v", got, want)
		}
	}

	// Each chain's agent ID gets its own polling loop.
	s.startPolling(ctx)
	time.Sleep(300 * time.Millisecond)
	cancel()

	mu.Lock()
	defer mu.Unlock()
	for _, id := range want {
		if !polledAgents[id] {
			t.Fatalf("expected gateway poll for agent %q; polled = %v", id, polledAgents)
		}
	}
	if !registeredChains[97] || !registeredChains[56] || !registeredChains[8453] {
		t.Fatalf("expected all chains registered; got %v", registeredChains)
	}
}
