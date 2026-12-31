package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A gateway that, like the real one, issues a token on first registration and
// wants it back for everything after that.
func strictGateway(t *testing.T, seen *[]string) *httptest.Server {
	registered := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorized := r.Header.Get("X-Agent-Token") == "secret"
		if r.URL.Path == "/gateway/agents/register-external" && !registered {
			registered, authorized = true, true
		}
		if !authorized {
			http.Error(w, `{"detail":"no token"}`, http.StatusUnauthorized)
			return
		}
		*seen = append(*seen, r.URL.Path)
		_ = json.NewEncoder(w).Encode(map[string]any{"agent_id": "erc8004:h", "gateway_token": "secret", "task_id": "t1", "payload": map[string]any{}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestExternalAgentKeepsItsTokenAcrossRestarts(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var seen []string
	gw := strictGateway(t, &seen)
	ctx := context.Background()

	for run := 0; run < 2; run++ {
		c := NewExternalAgentClient("h", gw.URL+"/", nil)
		if err := c.Register(ctx); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if c.PollTask(ctx, time.Second) == nil {
			t.Fatal("poll refused")
		}
		c.CompleteTask(ctx, "t1", map[string]any{}, "completed", "", 0)
		c.SendHeartbeat(ctx)
	}
	if len(seen) != 8 {
		t.Fatalf("gateway accepted %v", seen)
	}
}
