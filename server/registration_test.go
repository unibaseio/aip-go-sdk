package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/unibaseio/aip-go-sdk/auth"
	"github.com/unibaseio/aip-go-sdk/types"
)

const testKey = "0x0000000000000000000000000000000000000000000000000000000000000001"

// Wallet-key mode: a fresh one-time message is signed for every chain, and every
// chain's queue is polled by agent ID with that registration's own token.
func TestWalletKeyRegistrationAndTaskPolling(t *testing.T) {
	var mu sync.Mutex
	issued, spent := 0, map[string]bool{}
	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path == "/agents/register/challenge" {
			issued++
			_ = json.NewEncoder(w).Encode(map[string]any{"message": fmt.Sprintf("challenge %d for %v", issued, body["wallet"])})
			return
		}
		message, _ := body["message"].(string)
		want, _ := auth.SignMessage(testKey, message)
		if message == "" || spent[message] || body["signature"] != want {
			http.Error(w, "bad signature", http.StatusUnauthorized)
			return
		}
		spent[message] = true
		id := fmt.Sprintf("%v:0x8004:7", body["chain_id"])
		_ = json.NewEncoder(w).Encode(map[string]any{"agent_id": id, "gateway_token": "token-" + id})
	}))
	defer platform.Close()

	polled := make(chan string, 16)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		polled <- r.URL.Path + " " + r.URL.Query().Get("agent") + " " + r.Header.Get("X-Agent-Token")
		_, _ = w.Write([]byte("{}"))
	}))
	defer gateway.Close()

	handler := CreateSimpleHandler(func(context.Context, string) (string, error) { return "ok", nil }, false)
	s := New(types.AgentCard{Name: "A"}, handler, "127.0.0.1", 0, WithRegistration(&RegistrationConfig{
		Handle: "a", Name: "A", WalletKey: testKey, AIPEndpoint: platform.URL, GatewayURL: gateway.URL, ChainIDs: []int{56, 97},
	}, true))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.registerWithAIP(ctx)
	s.startPolling(ctx)

	got := map[string]bool{}
	for len(got) < 2 {
		select {
		case p := <-polled:
			got[p] = true
		case <-time.After(5 * time.Second):
			t.Fatalf("polled only %v", got)
		}
	}
	for _, chain := range []string{"56", "97"} {
		id := chain + ":0x8004:7"
		if !got["/gateway/tasks/poll "+id+" token-"+id] {
			t.Errorf("chain %s not polled with its own token: %v", chain, got)
		}
	}
}

// An agent registered out of band still polls its queue with its token.
func TestPollsForARegistrationMadeElsewhere(t *testing.T) {
	polled := make(chan string, 4)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		polled <- r.URL.Query().Get("agent") + " " + r.Header.Get("X-Agent-Token")
		_, _ = w.Write([]byte("{}"))
	}))
	defer gateway.Close()
	s := New(types.AgentCard{Name: "A"}, nil, "", 0,
		WithRegistration(&RegistrationConfig{Handle: "a", GatewayURL: gateway.URL}, false),
		WithRegistrations(map[string]any{"agent_id": "56:0x8004:7", "gateway_token": "tok"}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.startPolling(ctx)
	select {
	case got := <-polled:
		if got != "56:0x8004:7 tok" || s.registrations[0].chainID != 56 {
			t.Fatalf("polled %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("never polled")
	}
}
