package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/unibaseio/aip-go-sdk/a2a"
)

const taskJSON = `{"id":"T","contextId":"C","kind":"task","status":{"state":"completed"},"history":[{"kind":"message","messageId":"1","role":"agent","parts":[{"kind":"text","text":"42"}]}]}`

func ask(t *testing.T, h http.HandlerFunc) (string, error) {
	t.Helper()
	srv := httptest.NewServer(h)
	defer srv.Close()
	c := NewA2AClient(srv.URL, WithPollInterval(time.Millisecond), WithMaxPollTime(2*time.Second))
	task, err := c.SendTask(context.Background(), "56:0x8004:7", a2a.NewMessage(a2a.RoleUser, "m", "q"), SendTaskOptions{})
	if err != nil {
		return "", err
	}
	return a2a.GetMessageText(task.History[len(task.History)-1]), nil
}

func TestSendTaskToAPublicAgent(t *testing.T) {
	got, err := ask(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/gateway/a2a/56:0x8004:7" {
			t.Errorf("path %s", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","result":`+taskJSON+`}`)
	})
	if err != nil || got != "42" {
		t.Fatalf("%q %v", got, err)
	}
}

// Agents that poll: the gateway answers 202 and the client waits for the result.
func TestSendTaskToAPollingAgent(t *testing.T) {
	for name, result := range map[string]string{
		"go agent":     taskJSON,
		"python agent": `{"jsonrpc":"2.0","id":"x","result":` + taskJSON + `}`,
		"plain answer": `"42"`,
	} {
		polls := 0
		got, err := ask(t, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPost:
				w.WriteHeader(http.StatusAccepted)
				_, _ = io.WriteString(w, `{"jsonrpc":"2.0","result":{"task_id":"q1","status":"queued"}}`)
			case r.URL.Path == "/gateway/tasks/q1/status":
				if polls++; polls == 1 {
					w.WriteHeader(http.StatusBadGateway)
				} else if polls == 2 {
					_, _ = io.WriteString(w, `{"status":"processing"}`)
				} else {
					_, _ = io.WriteString(w, `{"status":"completed"}`)
				}
			case r.URL.Path == "/gateway/tasks/q1/result":
				_ = json.NewEncoder(w).Encode(map[string]any{"result": json.RawMessage(result)})
			}
		})
		if err != nil || got != "42" {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
}

func TestSendTaskReportsWhyItFailed(t *testing.T) {
	_, err := ask(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"detail":"Agent not found"}`, http.StatusNotFound)
	})
	if err == nil || !strings.Contains(err.Error(), "Agent not found") {
		t.Fatalf("%v", err)
	}
}
