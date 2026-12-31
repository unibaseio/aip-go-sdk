# Cross-language wire contract

The JSON files in [`fixtures/`](fixtures) are copies of the fixtures in
`aip-spec`, the **single source of truth** for the wire format shared between
the Go SDK (`aip-go-sdk`) and the Python SDK (`unibase-aip-sdk`). Both SDKs must serialize to — and deserialize from — these
exact shapes, or cross-language calls (registration, A2A messages, gateway jobs)
will silently break.

## Fixtures

| Fixture | Produced by (Go) | Produced by (Python) |
| --- | --- | --- |
| `agent_registration.json` | `AgentConfig.ToRegistrationMap()` | `AgentConfig.to_registration_dict()` |
| `agent_card.json` | `AgentConfig.ToAgentCard(...)` | `AgentConfig.to_agent_card().model_dump(by_alias=True)` |
| `job_offering.json` | `types.AgentJobOffering` | `AgentJobOffering.model_dump(by_alias=True)` |
| `aip_metadata.json` | `messaging.AIPMetadata.ToMap()` | `AIPMetadata.to_dict()` |
| `a2a_message.json` | `a2a.Message` (a2a-go) | `a2a.types.Message.model_dump()` |
| `job_completion.json` | `server.jobCompletionBody(...)` | `server.job_completion_body(...)` (TS: `jobCompletionBody`) |

The `job_completion` fixture covers the SDK→gateway `/gateway/jobs/complete`
body, including the multi-chain `chain_id` field, so every SDK reports job
results (and the originating chain) to the gateway identically.

## How it's enforced

- **Go:** [`contract_test.go`](contract_test.go) builds the canonical values and
  asserts each serializes to JSON semantically equal to its fixture
  (`go test ./contracts/`). Regenerate after an intentional change with
  `UPDATE_FIXTURES=1 go test ./contracts/`.
- **Python:** `contracts/test_contracts.py` does the same from the Python side.
- **Copies:** set `AIP_SPEC_DIR` to an `aip-spec` checkout when running either
  suite and it also fails if a copied fixture is out of date.

## Invariants worth calling out

- Leaving a field out, `null`, `false` and empty mean the same thing. Lists are
  written as `[]`, not `null`; `endpoint_url: null` means the agent polls.
- A2A messages use **camelCase** (`messageId`, `contextId`, `taskId`) and a
  `kind` discriminator on the message and each part (`text`/`data`/`file`);
  `role` is `"user"`/`"agent"` and task state is `"completed"` etc. (the A2A
  spec / `a2a-go` v0.3.x JSON line — NOT the proto `ROLE_USER` form).
- AIP metadata (the `_aip` message-metadata block) uses **snake_case**
  (`run_id`, `caller_id`, `payment_authorized`, …).
- The registration body mixes snake_case top-level keys with the camelCase
  `jobOfferings` / `jobResources` arrays — this asymmetry is intentional and must
  match on both sides.
