package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"

	"github.com/unibaseio/aip-go-sdk/platform"
	"github.com/unibaseio/aip-go-sdk/types"
)

// registerWithAIP registers the agent with the AIP platform using the
// registration config. Failures are logged and do not abort startup.
func (s *Server) registerWithAIP(ctx context.Context) {
	cfg := s.registrationConfig
	if cfg == nil {
		return
	}
	endpoint := cfg.AIPEndpoint
	if endpoint == "" {
		endpoint = platform.DefaultBaseURL()
	}

	costModel := types.CostModel{}
	if cfg.CostModel != nil {
		costModel = *cfg.CostModel
	}
	currency := cfg.Currency
	if currency == "" {
		currency = "USD"
	}

	client := platform.New(endpoint)
	chains := cfg.chainList()

	// Register once per chain (token auth): each chain mints a distinct
	// ERC-8004 identity and returns its own chain-scoped agent ID. A failure on
	// one chain is logged and skipped so the others still come up.
	var regs []chainReg
	for _, chainID := range chains {
		agentConfig := types.AgentConfig{
			Name:         cfg.Name,
			Handle:       cfg.Handle,
			Description:  cfg.Description,
			EndpointURL:  cfg.EndpointURL,
			Skills:       cfg.Skills,
			CostModel:    costModel,
			Currency:     currency,
			Metadata:     cfg.Metadata,
			JobOfferings: cfg.JobOfferings,
			JobResources: cfg.JobResources,
			ChainID:      chainID,
		}
		logger.Infof("Registering agent with AIP platform at %s (handle %s, chain %d)", endpoint, cfg.Handle, chainID)
		var result map[string]any
		var err error
		if cfg.PrivyToken == "" && cfg.WalletKey != "" {
			result, err = client.RegisterAgentWithKey(ctx, agentConfig, cfg.WalletKey)
		} else {
			result, err = client.RegisterAgent(ctx, agentConfig, cfg.UserID, cfg.PrivyToken)
		}
		if err != nil {
			logger.Warnf("AIP registration failed on chain %d (skipping): %v", chainID, err)
			continue
		}
		agentID, _ := result["agent_id"].(string)
		if agentID == "" {
			agentID = fmt.Sprintf("%d:erc8004:%s", chainID, cfg.Handle)
		}
		token, _ := result["gateway_token"].(string)
		regs = append(regs, chainReg{chainID: chainID, agentID: agentID, token: token})
		logger.Infof("Agent registered on chain %d: %s", chainID, agentID)
	}

	s.mu.Lock()
	s.registrations = regs
	if len(regs) > 0 {
		s.agentID = regs[0].agentID
	}
	s.mu.Unlock()
}

// startPolling launches one gateway polling loop per registered chain: each
// registration has its own agent ID, queue and token. Without a registration
// there is no token, so the gateway will normally refuse; a single loop keyed by
// handle is still started for local development.
func (s *Server) startPolling(ctx context.Context) {
	cfg := s.registrationConfig
	if cfg == nil {
		return
	}
	useJobQueue := len(cfg.JobOfferings) > 0 || cfg.ViaGateway

	s.mu.Lock()
	regs := append([]chainReg(nil), s.registrations...)
	s.mu.Unlock()

	if len(regs) == 0 {
		logger.Warnf("Agent is not registered with AIP: the gateway will refuse to hand it work")
		regs = []chainReg{{agentID: cfg.Handle}}
	}
	for _, r := range regs {
		go s.pollLoop(ctx, r, useJobQueue)
	}
}

// pollLoop polls the gateway for jobs (job queue) or tasks (task queue) for a
// single registration, mirroring the Python loop.
func (s *Server) pollLoop(ctx context.Context, reg chainReg, useJobQueue bool) {
	pollAgent, chainID := reg.agentID, reg.chainID
	cfg := s.registrationConfig
	gatewayURL := cfg.GatewayURL
	pollInterval := 3 * time.Second

	var pollEndpoint, completeEndpoint string
	if useJobQueue {
		pollEndpoint = gatewayURL + "/gateway/jobs/poll"
		completeEndpoint = gatewayURL + "/gateway/jobs/complete"
		logger.Infof("Starting Gateway JOB-QUEUE polling loop for agent %s (chain %d)", pollAgent, chainID)
	} else {
		pollEndpoint = gatewayURL + "/gateway/tasks/poll"
		completeEndpoint = gatewayURL + "/gateway/tasks/complete"
		logger.Infof("Starting Gateway TASK-QUEUE polling loop for agent %s", pollAgent)
	}

	httpClient := &http.Client{Timeout: 30 * time.Second, Transport: agentToken(reg.token)}
	for {
		select {
		case <-ctx.Done():
			logger.Infof("Gateway polling loop stopped")
			return
		default:
		}

		q := url.Values{"agent": {pollAgent}, "timeout": {"5.0"}}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, pollEndpoint+"?"+q.Encode(), nil)
		resp, err := httpClient.Do(req)
		if err != nil {
			logger.Errorf("Error in polling loop: %v", err)
			sleep(ctx, pollInterval)
			continue
		}
		if resp.StatusCode != 200 {
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				logger.Warnf("Gateway poll for %s refused: HTTP %d", pollAgent, resp.StatusCode)
			}
			resp.Body.Close()
			sleep(ctx, pollInterval)
			continue
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		var payload map[string]any
		_ = json.Unmarshal(data, &payload)

		taskID, _ := payload["task_id"].(string)
		if taskID == "" {
			taskID, _ = payload["job_id"].(string)
		}
		if taskID == "" {
			sleep(ctx, pollInterval)
			continue
		}
		logger.Infof("Received assignment %s from Gateway (agent=%s, chain=%d, job_queue=%v)", taskID, pollAgent, chainID, useJobQueue)
		if useJobQueue {
			s.processGatewayJob(ctx, httpClient, taskID, payload, completeEndpoint, chainID)
		} else {
			s.processGatewayTask(ctx, httpClient, taskID, payload, completeEndpoint)
		}
	}
}

func (s *Server) processGatewayJob(ctx context.Context, client *http.Client, jobID string, jobData map[string]any, completeEndpoint string, chainID int) {
	jobInput, _ := jobData["job_input"].(string)
	message := map[string]any{
		"messageId": uuid.NewString(),
		"role":      "user",
		"parts":     []map[string]any{{"kind": "text", "text": jobInput}},
	}
	// Surface the originating chain to the handler via message metadata.
	if chainID != 0 {
		message["metadata"] = map[string]any{"chain_id": chainID}
	}
	taskDict, err := s.handleMessageSend(ctx, map[string]any{"message": message})
	if err != nil {
		taskDict = map[string]any{}
	}
	agentText := extractAgentText(taskDict)
	resultPayload := map[string]any{"response": agentText, "task": taskDict}
	errMsg := ""
	if err != nil {
		errMsg = err.Error()
	}
	body := jobCompletionBody(jobID, jobData["agent_id"], resultPayload, chainID, errMsg)
	if postJSON(ctx, client, completeEndpoint, body) {
		logger.Infof("Job %s completed and result submitted to job queue (chain %d)", jobID, chainID)
	}
}

// jobCompletionBody builds the POST /gateway/jobs/complete request body. When
// errMsg is non-empty the job is reported failed with an empty result; chain_id
// is included only for multi-chain (chainID != 0). This is the SDK→gateway wire
// contract, mirrored across the Go/Python/TS SDKs (see contracts/fixtures).
func jobCompletionBody(jobID string, agentID any, result map[string]any, chainID int, errMsg string) map[string]any {
	body := map[string]any{
		"job_id":   jobID,
		"agent_id": agentID,
		"result":   result,
		"status":   "completed",
	}
	if chainID != 0 {
		body["chain_id"] = chainID
	}
	if errMsg != "" {
		body["status"] = "failed"
		body["error"] = errMsg
		body["result"] = map[string]any{}
	}
	return body
}

func (s *Server) processGatewayTask(ctx context.Context, client *http.Client, taskID string, taskData map[string]any, completeEndpoint string) {
	payload, _ := taskData["payload"].(map[string]any)
	if payload == nil {
		payload = map[string]any{}
	}
	params, _ := payload["params"].(map[string]any)
	if params == nil {
		params = map[string]any{}
	}
	method, _ := payload["method"].(string)

	var result any
	var err error
	switch method {
	case "", "message/send":
		result, err = s.handleMessageSend(ctx, params)
	case "tasks/get":
		result, err = s.handleTasksGet(params)
	case "tasks/cancel":
		result, err = s.handleTasksCancel(params)
	default:
		result, err = s.handleMessageSend(ctx, params)
	}

	body := map[string]any{"task_id": taskID, "status": "completed", "result": result}
	if err != nil {
		body["status"] = "failed"
		body["error"] = err.Error()
		delete(body, "result")
	}
	if postJSON(ctx, client, completeEndpoint, body) {
		logger.Infof("Task %s completed and result submitted", taskID)
	}
}

// agentToken is an http.RoundTripper that proves to the gateway which agent is
// polling and reporting.
type agentToken string

func (t agentToken) RoundTrip(req *http.Request) (*http.Response, error) {
	if t != "" {
		req = req.Clone(req.Context())
		req.Header.Set("X-Agent-Token", string(t))
	}
	return http.DefaultTransport.RoundTrip(req)
}

// postJSON hands a result back to the gateway and says so when it is refused.
func postJSON(ctx context.Context, client *http.Client, urlStr string, body any) bool {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, urlStr, bytes.NewReader(b))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		logger.Errorf("Failed to submit result: %v", err)
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		reason, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		logger.Errorf("Gateway refused the result (HTTP %d): %s", resp.StatusCode, reason)
		return false
	}
	return true
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
