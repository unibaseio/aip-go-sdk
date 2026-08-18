package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// TestJobCompletionContract locks the SDK→gateway job-completion wire shape,
// including the multi-chain chain_id field, against the shared golden fixture
// that the Python/TS SDKs mirror.
func TestJobCompletionContract(t *testing.T) {
	got := jobCompletionBody(
		"job-1", "97:reg:demo",
		map[string]any{"response": "hello", "task": map[string]any{}},
		97, "",
	)

	gotJSON, _ := json.Marshal(got)
	var gotNorm any
	if err := json.Unmarshal(gotJSON, &gotNorm); err != nil {
		t.Fatalf("normalize: %v", err)
	}

	wantBytes, err := os.ReadFile(filepath.Join("..", "contracts", "fixtures", "job_completion.json"))
	if err != nil {
		t.Fatalf("read fixture (regenerate if the contract changed): %v", err)
	}
	var want any
	if err := json.Unmarshal(wantBytes, &want); err != nil {
		t.Fatalf("invalid fixture: %v", err)
	}

	if !reflect.DeepEqual(gotNorm, want) {
		t.Fatalf("job completion contract drift\n got: %s\nwant: %s", gotJSON, wantBytes)
	}
}

// TestJobCompletionFailure verifies the failed-job shape (empty result + error).
func TestJobCompletionFailure(t *testing.T) {
	got := jobCompletionBody("job-2", "56:reg:demo", map[string]any{"response": "x"}, 56, "boom")
	if got["status"] != "failed" || got["error"] != "boom" {
		t.Fatalf("expected failed status with error, got %v", got)
	}
	if r, ok := got["result"].(map[string]any); !ok || len(r) != 0 {
		t.Fatalf("expected empty result on failure, got %v", got["result"])
	}
	if got["chain_id"] != 56 {
		t.Fatalf("expected chain_id 56, got %v", got["chain_id"])
	}
}
