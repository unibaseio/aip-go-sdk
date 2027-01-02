package platform

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRunCallsTheAgentAsTheTokenHolder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.EscapedPath() != "/invoke/56:0x8004:7/stream" || r.Header.Get("Authorization") != "Bearer jwt" ||
			body["message"] != "hi" || body["chain_id"] != float64(56) {
			t.Errorf("%s %v %v", r.URL.EscapedPath(), r.Header, body)
		}
		_, _ = io.WriteString(w, "data: {\"type\":\"payment_settled\",\"amount\":1,\"run_id\":\"r\"}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"run_completed\",\"output\":{\"a\":1},\"run_id\":\"r\"}\n\n")
	}))
	defer srv.Close()
	c := New(srv.URL, WithToken("jwt"))
	res, err := c.Run(context.Background(), "hi", RunOptions{Agent: "56:0x8004:7", ChainID: 56})
	if err != nil || !res.Success() || res.RunID != "r" || res.Output() == nil || len(res.Payments) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestRunReportsTheServersError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "data: {\"type\":\"run_error\",\"error\":\"boom\"}\n\n")
	}))
	defer srv.Close()
	res, _ := New(srv.URL).Run(context.Background(), "hi", RunOptions{})
	if res.Success() || res.Error != "boom" {
		t.Fatalf("%+v", res)
	}
}
