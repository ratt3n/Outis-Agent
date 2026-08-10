# DeepAgent Interactive Mode Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use `subagent-driven-development` (recommended) or `executing-plans` to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add an opt-in `--interactive` REPL that preserves conversation history and renders streamed assistant and tool output with real terminal line breaks.

**Architecture:** Keep the one-shot stdout JSON Lines protocol unchanged. Reuse one DeepAgent runner per interactive session; the REPL owns message history and a text renderer writes decoded message content to the terminal.

**Tech Stack:** Go 1.25, Kingpin v2, Eino ADK DeepAgent, `bufio`, `encoding/json`, `io`, `log/slog`, Go testing.

---

## File structure

- Modify: `cmd/deepAgent/main.go` — Kingpin flag, runner setup, input loop, text renderer, message history.
- Modify: `cmd/deepAgent/main_test.go` — exit command, multiline renderer, history, REPL-input tests.

The workspace is not a Git repository, so omit the normal commit steps.

### Task 1: Define and test the interactive input boundary

**Files:**

- Modify: `cmd/deepAgent/main.go`
- Test: `cmd/deepAgent/main_test.go`

- [ ] **Step 1: Write the failing exit-command test**

```go
func TestIsExitCommand(t *testing.T) {
	for _, input := range []string{"/exit", "/quit", "  /exit  "} {
		if !isExitCommand(input) {
			t.Fatalf("isExitCommand(%q) = false, want true", input)
		}
	}
	if isExitCommand("/exiting") {
		t.Fatal("isExitCommand(\"/exiting\") = true, want false")
	}
}
```

- [ ] **Step 2: Verify that the test fails**

Run `go test ./cmd/deepAgent -run '^TestIsExitCommand$'`.

Expected: compilation failure mentioning `undefined: isExitCommand`.

- [ ] **Step 3: Add the smallest implementation**

```go
func isExitCommand(input string) bool {
	switch strings.TrimSpace(input) {
	case "/exit", "/quit":
		return true
	default:
		return false
	}
}
```

- [ ] **Step 4: Verify the focused test passes**

Run `go test ./cmd/deepAgent -run '^TestIsExitCommand$'`.

Expected: exit 0.

### Task 2: Render complete messages as terminal text and retain history

**Files:**

- Modify: `cmd/deepAgent/main.go`
- Test: `cmd/deepAgent/main_test.go`

- [ ] **Step 1: Write failing renderer and history tests**

```go
func TestInteractiveRendererWritesAssistantNewlines(t *testing.T) {
	var output bytes.Buffer
	renderer := newInteractiveRenderer(&output)

	if err := renderer.renderComplete(schema.AssistantMessage("first line\nsecond line", nil)); err != nil {
		t.Fatalf("renderComplete() error = %v", err)
	}
	if got, want := output.String(), "first line\nsecond line\n"; got != want {
		t.Fatalf("rendered output = %q, want %q", got, want)
	}
}

func TestMessageHistoryStoresOnlyCompleteMessages(t *testing.T) {
	history := newMessageHistory()
	history.add(schema.AssistantMessage("complete", nil))

	got := history.messages()
	if len(got) != 1 || got[0].Content != "complete" {
		t.Fatalf("history = %#v, want one complete assistant message", got)
	}
}
```

- [ ] **Step 2: Verify the tests fail**

Run `go test ./cmd/deepAgent -run '^(TestInteractiveRendererWritesAssistantNewlines|TestMessageHistoryStoresOnlyCompleteMessages)$'`.

Expected: compilation failure mentioning `newInteractiveRenderer` and `newMessageHistory`.

- [ ] **Step 3: Implement the text renderer and history container**

```go
type interactiveRenderer struct {
	writer io.Writer
}

func newInteractiveRenderer(writer io.Writer) *interactiveRenderer {
	return &interactiveRenderer{writer: writer}
}

func (renderer *interactiveRenderer) renderComplete(message *schema.Message) error {
	if message == nil {
		return errors.New("cannot render a nil message")
	}
	if message.Role == schema.Assistant {
		_, err := io.WriteString(renderer.writer, message.Content+"\n")
		return err
	}
	_, err := io.WriteString(renderer.writer, "["+string(message.Role)+"] "+message.Content+"\n")
	return err
}

type messageHistory struct {
	messagesValue []*schema.Message
}

func newMessageHistory() *messageHistory { return &messageHistory{} }

// add receives complete messages only: saving stream chunks would duplicate
// partial model output when the next user turn reuses the conversation.
func (history *messageHistory) add(message *schema.Message) {
	if message != nil {
		history.messagesValue = append(history.messagesValue, message)
	}
}

func (history *messageHistory) messages() []*schema.Message {
	return append([]*schema.Message(nil), history.messagesValue...)
}
```

- [ ] **Step 4: Verify the focused tests pass**

Run `go test ./cmd/deepAgent -run '^(TestInteractiveRendererWritesAssistantNewlines|TestMessageHistoryStoresOnlyCompleteMessages)$'`.

Expected: exit 0.

### Task 3: Add the Kingpin flag and execute the REPL with persisted context

**Files:**

- Modify: `cmd/deepAgent/main.go`
- Test: `cmd/deepAgent/main_test.go`

- [ ] **Step 1: Write the failing REPL-termination test**

```go
func TestReadInteractiveInputStopsAtExit(t *testing.T) {
	var received []string
	err := readInteractiveInput(strings.NewReader("/exit\n"), func(input string) error {
		received = append(received, input)
		return nil
	})
	if err != nil {
		t.Fatalf("readInteractiveInput() error = %v", err)
	}
	if len(received) != 0 {
		t.Fatalf("received = %v, want no task", received)
	}
}
```

- [ ] **Step 2: Verify the test fails**

Run `go test ./cmd/deepAgent -run '^TestReadInteractiveInputStopsAtExit$'`.

Expected: compilation failure mentioning `undefined: readInteractiveInput`.

- [ ] **Step 3: Add the flag and input loop**

Declare the flag with the existing Kingpin globals:

```go
interactive = kingpin.Flag("interactive", "进入持续对话模式；输入 /exit 或 /quit 退出").Bool()
```

Declare the task without `.Required()`. In `main`, call `runInteractive` when
`*interactive` is true and reject an empty task otherwise. Add:

```go
func readInteractiveInput(reader io.Reader, handle func(string) error) error {
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		input := strings.TrimSpace(scanner.Text())
		if input == "" {
			continue
		}
		if isExitCommand(input) {
			return nil
		}
		if err := handle(input); err != nil {
			return err
		}
	}
	return scanner.Err()
}
```

Extract shared config/model/backend/agent/runner construction from `run`.
`runInteractive` initializes that runtime lazily on the first real user line,
then reuses it for the rest of the session. This lets `/exit` terminate before
an API key is required. Each real line is added as `schema.UserMessage` to
`messageHistory`; the agent runs with the full history, assistant chunks are
written directly to the text renderer, and only the concatenated stream
completion is saved. Print tool calls and results with `[tool <name>]` labels.
Do not alter `dumpEvents`: one-shot mode must remain JSON Lines.

- [ ] **Step 4: Verify focused and package tests**

Run:

```bash
go test ./cmd/deepAgent -run '^TestReadInteractiveInputStopsAtExit$'
go test ./...
```

Expected: both commands exit 0.

### Task 4: Format and verify the CLI contracts

**Files:**

- Modify: `cmd/deepAgent/main.go`
- Modify: `cmd/deepAgent/main_test.go`

- [ ] **Step 1: Format the modified files**

Run `gofmt -w cmd/deepAgent/main.go cmd/deepAgent/main_test.go`.

- [ ] **Step 2: Run regression checks**

Run:

```bash
go test ./...
go vet ./...
```

Expected: both commands exit 0.

- [ ] **Step 3: Verify help and exit without a model call**

Run:

```bash
go run ./cmd/deepAgent --help
printf '/exit\n' | go run ./cmd/deepAgent --interactive
```

Expected: help documents `--interactive`; the second command exits cleanly
before requiring an API key.
