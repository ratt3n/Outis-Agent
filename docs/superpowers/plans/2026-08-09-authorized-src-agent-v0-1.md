# Authorized SRC Agent v0.1 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build the smallest runnable authorized-SRC control loop around one Eino DeepAgent: exact-host Run, three identities, persistent credential references, shell/HTTP/browser tool seams, local dialogue plus live logs, and a minimal candidate report.

**Architecture:** Keep the existing `cmd/deepAgent` demo intact as a reference. Add a new `src` application with a thin control plane: `RunController` owns Run/Turn state and events, `ToolRegistry` converts built-in and external tools into Eino tools, and `CredentialStore` keeps secrets out of model messages. The first browser implementation is an adapter seam; MCP loading is implemented as a separate provider so the Agent loop only sees Eino `tool.BaseTool` values.

**Tech Stack:** Go 1.25, Eino v0.9.6 ADK/DeepAgent, local HTTP server, SSE, JSON files for v0.1 run/credential persistence, Eino MCP adapter when dependency compatibility is verified, Go standard-library tests.

---

## File map before implementation

- Create: `src/main.go` — production entrypoint and HTTP server startup.
- Create: `src/app/app.go` — dependency wiring and RunController construction.
- Create: `src/domain/types.go` — identity, scope, Run/Turn state, tool context, candidate/report data.
- Create: `src/domain/scope.go` — exact-host policy and URL validation.
- Create: `src/domain/events.go` — ordered event model and in-memory event sink.
- Create: `src/domain/types_test.go`, `src/domain/scope_test.go`, `src/domain/events_test.go` — pure behavior tests.
- Create: `src/credentials/store.go`, `src/credentials/file_store.go` — persistent credential references and file-backed v0.1 store.
- Create: `src/credentials/file_store_test.go` — persistence and identity isolation tests.
- Create: `src/tools/registry.go`, `src/tools/builtin_http.go`, `src/tools/mcp.go` — Eino tool registration and providers.
- Create: `src/tools/registry_test.go`, `src/tools/builtin_http_test.go` — registry and exact-host HTTP tests.
- Create: `src/runtime/deepagent.go` — DeepAgent construction and Runner integration.
- Create: `src/runtime/deepagent_test.go` — fake-model/tool wiring tests that do not require a live API key.
- Create: `src/control/controller.go`, `src/control/controller_test.go` — Run lifecycle, event persistence hook, auth wait/resume boundary.
- Create: `src/web/server.go`, `src/web/server_test.go` — HTTP/SSE endpoints and structured auth/stop input.
- Create: `src/web/static/index.html` — minimal dialogue/log UI embedded or served by the Go server.
- Modify: `go.mod`, `go.sum` — only dependencies that compile against the pinned Eino version.
- Preserve: `cmd/deepAgent/main.go`, `cmd/deepAgent/main_test.go` — existing demo remains unchanged.

## Task 1: Establish the pure domain contract

**Files:**
- Create: `src/domain/types.go`
- Create: `src/domain/scope.go`
- Create: `src/domain/events.go`
- Test: `src/domain/types_test.go`, `src/domain/scope_test.go`, `src/domain/events_test.go`

- [ ] **Step 1: Write failing tests for identities, state transitions, exact-host matching, and ordered events.**

Tests must cover: the three allowed identities; rejection of unknown identities; exact host accepts the configured host and rejects a subdomain; a redirect/URL with another host is out of scope; event sequence numbers increase; invalid Run/Turn transitions return an error.

- [ ] **Step 2: Run the focused tests and verify the expected missing-package failures.**

Run: `go test ./src/domain -count=1`

Expected: FAIL because the new package and types do not exist yet.

- [ ] **Step 3: Implement the minimal domain types and pure functions.**

Use typed constants for `anonymous`, `account_a`, `account_b`, `created`, `active`, `waiting_auth`, `completed`, `failed`, and `canceled`. Store a normalized target host in `Scope`; compare URL hostnames case-insensitively but do not accept suffix/subdomain matches. Make `EventSink.Append` assign a monotonically increasing sequence number.

- [ ] **Step 4: Run focused tests and then the existing suite.**

Run: `go test ./src/domain -count=1 && go test ./cmd/deepAgent -count=1`

Expected: both commands PASS; no existing demo files change.

## Task 2: Add persistent credential references without exposing secrets

**Files:**
- Create: `src/credentials/store.go`
- Create: `src/credentials/file_store.go`
- Test: `src/credentials/file_store_test.go`

- [ ] **Step 1: Write failing tests for per-identity persistence and opaque references.**

Tests must save a password and raw Cookie header for `account_a`, reload a new store instance, retrieve only through the returned reference, verify `account_b` cannot retrieve `account_a` data, and verify missing references return an error.

- [ ] **Step 2: Run `go test ./src/credentials -count=1` and verify it fails because the store is absent.**

- [ ] **Step 3: Implement the minimal file-backed store.**

Define `CredentialRef`, `Credential`, and a `Store` interface. Persist JSON records under an application data directory with restrictive file permissions; keep raw secret values out of return values used by the Agent. Do not add an encryption dependency in this slice; keep the file backend behind the interface so an OS-keychain/encrypted backend can replace it.

- [ ] **Step 4: Run focused and repository tests.**

Run: `go test ./src/credentials -count=1 && go test ./... -count=1`

Expected: PASS.

## Task 3: Implement ToolRegistry and exact-host HTTP tool

**Files:**
- Create: `src/tools/registry.go`
- Create: `src/tools/builtin_http.go`
- Test: `src/tools/registry_test.go`, `src/tools/builtin_http_test.go`

- [ ] **Step 1: Write failing tests for Eino tool registration and scope rejection.**

Use an `httptest.Server` whose hostname is injected through a test scope. Assert that an allowed request returns a bounded textual result and that a different hostname/subdomain is rejected before the network client runs. Assert the registry returns Eino `tool.BaseTool` values and preserves tool names.

- [ ] **Step 2: Run `go test ./src/tools -count=1` and verify the expected missing-package failures.**

- [ ] **Step 3: Implement the minimal registry and HTTP tool.**

`ToolRegistry.Tools(ctx, runContext)` returns `[]tool.BaseTool`. Implement `http_request` as an Eino invokable tool with URL, method, headers, and body arguments; inject the current identity and credential reference through context, not model-visible arguments. Enforce exact-host scope for the request URL and return a short response summary while sending full response bytes to an event/artifact hook when available.

- [ ] **Step 4: Run focused tests and `go vet`.**

Run: `go test ./src/tools -count=1 && go vet ./src/tools`

Expected: PASS with no vet diagnostics.

## Task 4: Add external MCP loading behind ToolRegistry

**Files:**
- Modify: `go.mod`, `go.sum`
- Create: `src/tools/mcp.go`
- Test: `src/tools/mcp_test.go`

- [ ] **Step 1: Add a failing adapter test using a fake MCP client.**

The test should verify that an MCP tool list is converted into Eino `tool.BaseTool` values and that an allowlisted tool name is retained while an unlisted tool is excluded.

- [ ] **Step 2: Run the focused test and verify the dependency/API failure before adding the adapter dependency.**

Run: `go test ./src/tools -run MCP -count=1`

Expected: FAIL because the project does not yet declare the Eino MCP adapter.

- [ ] **Step 3: Add the pinned Eino MCP adapter and implement stdio/SSE provider construction.**

Use the locally verified `github.com/cloudwego/eino-ext/components/tool/mcp` adapter. Keep transport configuration outside the Agent: a provider starts/initializes an MCP client, calls `GetTools`, and returns the resulting Eino tools to `ToolRegistry`. Support a configured tool-name allowlist; do not let the model discover arbitrary installed MCP servers.

- [ ] **Step 4: Run MCP tests and the full Go suite.**

Run: `go test ./src/tools -run MCP -count=1 && go test ./... -count=1`

Expected: PASS. If the pinned adapter is incompatible with Eino v0.9.6, stop at the dependency boundary and record the exact compile error before changing versions.

## Task 5: Wire one DeepAgent runtime with Eino tools and streaming events

**Files:**
- Create: `src/runtime/deepagent.go`
- Test: `src/runtime/deepagent_test.go`

- [ ] **Step 1: Write a failing test for runtime construction with a fake tool provider.**

The test must assert that the runtime is configured with one DeepAgent, `WithoutGeneralSubAgent: true`, the supplied Eino tools, and streaming enabled; it must not require a live model API key.

- [ ] **Step 2: Run `go test ./src/runtime -count=1` and verify the missing-runtime failure.**

- [ ] **Step 3: Implement the runtime adapter.**

Reuse the current model configuration pattern from `cmd/deepAgent/main.go`, but do not copy its CLI/REPL renderer. Build `deep.Config` with `StreamingShell` plus `ToolsConfig` from `ToolRegistry`, create an `adk.Runner`, and translate Eino agent events into the domain `EventSink`. Keep the model provider configurable through the existing YAML fields.

- [ ] **Step 4: Run focused runtime tests and the existing demo tests.**

Run: `go test ./src/runtime -count=1 && go test ./cmd/deepAgent -count=1`

Expected: PASS without invoking a live model.

## Task 6: Implement RunController and authentication wait boundary

**Files:**
- Create: `src/control/controller.go`
- Test: `src/control/controller_test.go`

- [ ] **Step 1: Write failing controller tests for create/start, stop, and auth-wait input.**

Tests must assert: a Run starts in `created`, start moves it to `active`; stop moves it to `canceled`; an auth request records `waiting_auth` with a non-secret prompt; submitting a credential stores it and makes the Run resumable without exposing the secret in emitted events.

- [ ] **Step 2: Run `go test ./src/control -count=1` and verify the expected missing-controller failure.**

- [ ] **Step 3: Implement the controller around the runtime, stores, and event sink.**

Keep the controller single-run serialized for v0.1. Give every tool invocation the current `RunContext`. Use Eino interrupt/resume APIs only at this boundary; do not add a second conversation history implementation. Persist a minimal candidate record with status `observed` or `candidate` and evidence/event references.

- [ ] **Step 4: Run focused controller tests and all package tests.**

Run: `go test ./src/control -count=1 && go test ./... -count=1`

Expected: PASS.

## Task 7: Add local Web UI, SSE logs, and the formal entrypoint

**Files:**
- Create: `src/web/server.go`
- Create: `src/web/server_test.go`
- Create: `src/web/static/index.html`
- Create: `src/main.go`
- Create: `src/app/app.go`

- [ ] **Step 1: Write failing HTTP tests for health, Run creation, event stream, auth submission, and stop.**

Use `httptest.NewServer`. Assert JSON responses contain no credential value; assert SSE emits ordered event IDs; assert auth and stop requests are structured and rejected for unknown Run IDs.

- [ ] **Step 2: Run `go test ./src/web -count=1` and verify the missing-server failure.**

- [ ] **Step 3: Implement the minimal server and static page.**

Expose `POST /api/runs`, `GET /api/runs/{id}/events` via SSE, `POST /api/runs/{id}/auth`, and `POST /api/runs/{id}/stop`. Serve a single local page with a dialogue pane, log pane, identity selector, credential form, and stop button. Write the event to the store before broadcasting it to connected SSE clients.

- [ ] **Step 4: Implement `src/main.go` wiring and run the package build/test smoke test.**

Run: `go test ./src/... -count=1`

Expected: PASS; the `src` entrypoint and all supporting packages compile, and the server configuration binds only to localhost by default.

## Task 8: Add minimal report output and end-to-end smoke coverage

**Files:**
- Create: `src/report/report.go`
- Create: `src/report/report_test.go`
- Create: `src/e2e/smoke_test.go`

- [ ] **Step 1: Write a failing report test for one observed/candidate result.**

Assert the report includes target host, identity, timestamps, candidate status, concise observations, and event/evidence references, and excludes password/Cookie values.

- [ ] **Step 2: Run the focused test and verify it fails before the report writer exists.**

- [ ] **Step 3: Implement the smallest Markdown/JSON report writer.**

Generate a deterministic report under the Run artifact directory. Keep raw tool output in artifacts and put only bounded summaries in the model-facing result.

- [ ] **Step 4: Run the complete verification set.**

Run: `gofmt -w src cmd/src && go test ./... -count=1 && go vet ./...`

Expected: all tests PASS and `go vet` is clean. Manually open the local UI and verify one anonymous Run, one auth-wait interaction, and one final minimal report before claiming the v0.1 loop is complete.

## Deferred after this plan

- Browser-provider selection and a real Browser MCP spike after the generic MCP seam is green.
- Multi-Run concurrency, wildcard/subdomain discovery, advanced redirect/SSO policy, output compression, strict containers, and full vulnerability/POC prompt systems.
