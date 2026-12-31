package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/unibaseio/aip-go-sdk/a2a"
	"github.com/unibaseio/aip-go-sdk/agent"
	"github.com/unibaseio/aip-go-sdk/types"
)

// GatewayError is a gateway communication error.
type GatewayError struct {
	Message    string
	StatusCode int
}

func (e *GatewayError) Error() string { return e.Message }

// TaskTimeoutError indicates a task exceeded its polling deadline.
type TaskTimeoutError struct {
	TaskID  string
	Timeout time.Duration
}

func (e *TaskTimeoutError) Error() string {
	return fmt.Sprintf("Task %s timed out after %s", e.TaskID, e.Timeout)
}

// A2AClient performs gateway-mediated agent communication. The gateway knows how
// each agent is reached: it forwards to agents with a public endpoint and queues
// for agents that poll, in which case SendTask waits for the answer.
type A2AClient struct {
	gatewayURL   string
	timeout      time.Duration
	pollInterval time.Duration
	maxPollTime  time.Duration
	headers      map[string]string
	http         *http.Client

	mu         sync.Mutex
	agentCards map[string]*types.AgentCard
}

// A2AOption customizes an A2AClient.
type A2AOption func(*A2AClient)

// WithPollInterval sets how often a queued task is checked.
func WithPollInterval(d time.Duration) A2AOption { return func(c *A2AClient) { c.pollInterval = d } }

// WithMaxPollTime sets how long to wait for a queued task.
func WithMaxPollTime(d time.Duration) A2AOption { return func(c *A2AClient) { c.maxPollTime = d } }

// WithA2AHeaders sets default request headers.
func WithA2AHeaders(h map[string]string) A2AOption { return func(c *A2AClient) { c.headers = h } }

// WithA2ATimeout sets the per-request timeout.
func WithA2ATimeout(d time.Duration) A2AOption { return func(c *A2AClient) { c.timeout = d } }

// NewA2AClient creates a gateway A2A client.
func NewA2AClient(gatewayURL string, opts ...A2AOption) *A2AClient {
	c := &A2AClient{
		gatewayURL:   strings.TrimRight(gatewayURL, "/"),
		timeout:      60 * time.Second,
		pollInterval: time.Second,
		maxPollTime:  300 * time.Second,
		headers:      map[string]string{},
		agentCards:   map[string]*types.AgentCard{},
	}
	for _, o := range opts {
		o(c)
	}
	c.http = &http.Client{Timeout: c.timeout}
	return c
}

func (c *A2AClient) applyHeaders(req *http.Request) {
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
}

// do executes a gateway JSON request and decodes the response into out.
func (c *A2AClient) do(ctx context.Context, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.gatewayURL+path, reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.applyHeaders(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &GatewayError{Message: fmt.Sprintf("gateway error: HTTP %d: %s", resp.StatusCode, string(data)), StatusCode: resp.StatusCode}
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

// SendTaskOptions configure a SendTask call.
type SendTaskOptions struct {
	TaskID     string
	ContextID  string
	AIPContext *agent.AIPContext
}

// SendTask sends a message to an agent and waits for its Task.
func (c *A2AClient) SendTask(ctx context.Context, agentID string, message *a2a.Message, opts SendTaskOptions) (*a2a.Task, error) {
	if opts.AIPContext != nil {
		message = agent.WrapMessage(message, opts.AIPContext)
	}
	taskID := opts.TaskID
	if taskID == "" {
		taskID = uuid.NewString()
	}
	params := map[string]any{"id": taskID, "message": message}
	if opts.ContextID != "" {
		params["contextId"] = opts.ContextID
	}
	if message.Metadata != nil {
		params["metadata"] = message.Metadata
	}
	request := map[string]any{"jsonrpc": "2.0", "method": "message/send", "params": params, "id": taskID}

	var reply struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
			Code    int    `json:"code"`
		} `json:"error"`
	}
	if err := c.do(ctx, http.MethodPost, "/gateway/a2a/"+url.PathEscape(agentID), request, &reply); err != nil {
		return nil, err
	}
	if reply.Error != nil {
		return nil, &GatewayError{Message: "Task failed: " + reply.Error.Message, StatusCode: reply.Error.Code}
	}

	result := reply.Result
	var queued struct {
		TaskID string `json:"task_id"`
		Status any    `json:"status"`
	}
	if json.Unmarshal(result, &queued) == nil && queued.TaskID != "" && queued.Status == "queued" {
		var err error
		if result, err = c.waitForResult(ctx, queued.TaskID); err != nil {
			return nil, err
		}
	}
	return toTask(result, taskID, opts.ContextID, message)
}

// waitForResult polls the gateway until the agent has answered a queued task.
func (c *A2AClient) waitForResult(ctx context.Context, queueID string) (json.RawMessage, error) {
	path := "/gateway/tasks/" + queueID
	deadline := time.Now().Add(c.maxPollTime)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(c.pollInterval):
		}

		var status struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		if err := c.do(ctx, http.MethodGet, path+"/status", nil, &status); err != nil {
			if refused(err) {
				return nil, err
			}
			continue
		}
		switch status.Status {
		case "completed":
			var done struct {
				Result json.RawMessage `json:"result"`
			}
			if err := c.do(ctx, http.MethodGet, path+"/result", nil, &done); err != nil {
				if refused(err) {
					return nil, err
				}
				continue
			}
			// Python agents answer with a JSON-RPC response around the Task.
			var rpc struct {
				JSONRPC string          `json:"jsonrpc"`
				Result  json.RawMessage `json:"result"`
				Error   *struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			if json.Unmarshal(done.Result, &rpc) == nil && rpc.JSONRPC != "" {
				if rpc.Error != nil {
					return nil, &GatewayError{Message: "Task failed: " + rpc.Error.Message}
				}
				return rpc.Result, nil
			}
			return done.Result, nil
		case "failed", "timeout", "canceled", "cancelled":
			message := status.Error
			if message == "" {
				message = status.Status
			}
			return nil, &GatewayError{Message: "Task failed: " + message}
		}
	}
	return nil, &TaskTimeoutError{TaskID: queueID, Timeout: c.maxPollTime}
}

// refused reports whether the gateway gave a definite no; anything else (a 5xx,
// a dropped connection) is worth another try.
func refused(err error) bool {
	var gwErr *GatewayError
	return errors.As(err, &gwErr) && gwErr.StatusCode < 500
}

// toTask returns the agent's answer as a Task, whatever shape it chose: A2A lets
// message/send answer with a Task or a Message, and simple queue agents answer
// with plain JSON. Callers read a Task's history either way.
func toTask(raw json.RawMessage, taskID, contextID string, message *a2a.Message) (*a2a.Task, error) {
	if contextID == "" {
		contextID = taskID
	}
	var shape map[string]json.RawMessage
	_ = json.Unmarshal(raw, &shape)
	if status := strings.TrimSpace(string(shape["status"])); strings.HasPrefix(status, "{") {
		var task a2a.Task
		if err := json.Unmarshal(raw, &task); err != nil {
			return nil, err
		}
		if task.ID == "" {
			task.ID = a2a.TaskID(taskID)
		}
		if task.ContextID == "" {
			task.ContextID = contextID
		}
		return &task, nil
	}

	var reply *a2a.Message
	if shape["role"] != nil && shape["parts"] != nil {
		reply = &a2a.Message{}
		if err := json.Unmarshal(raw, reply); err != nil {
			return nil, err
		}
	} else {
		text := string(raw)
		_ = json.Unmarshal(raw, &text) // a JSON string is its own text
		reply = a2a.NewMessage(a2a.RoleAgent, uuid.NewString(), text)
	}
	return &a2a.Task{
		ID:        a2a.TaskID(taskID),
		ContextID: contextID,
		Status:    a2a.TaskStatus{State: a2a.TaskStateCompleted},
		History:   []*a2a.Message{message, reply},
	}, nil
}

// GetAgentCard fetches (and caches) an agent's card via the gateway.
func (c *A2AClient) GetAgentCard(ctx context.Context, agentID string) (*types.AgentCard, error) {
	c.mu.Lock()
	if card, ok := c.agentCards[agentID]; ok {
		c.mu.Unlock()
		return card, nil
	}
	c.mu.Unlock()

	var card types.AgentCard
	if err := c.do(ctx, http.MethodGet, "/gateway/agents/"+agentID+"/card", nil, &card); err != nil {
		return nil, nil
	}
	c.mu.Lock()
	c.agentCards[agentID] = &card
	c.mu.Unlock()
	return &card, nil
}

// DiscoverAgent fetches an agent card from a well-known endpoint URL.
func (c *A2AClient) DiscoverAgent(ctx context.Context, endpointURL string) (*types.AgentCard, error) {
	endpointURL = strings.TrimRight(endpointURL, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpointURL+"/.well-known/agent-card.json", nil)
	if err != nil {
		return nil, err
	}
	c.applyHeaders(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nil
	}
	data, _ := io.ReadAll(resp.Body)
	var card types.AgentCard
	if err := json.Unmarshal(data, &card); err != nil {
		return nil, nil
	}
	c.mu.Lock()
	c.agentCards[card.Name] = &card
	c.mu.Unlock()
	return &card, nil
}
