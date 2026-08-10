# DeepAgent interactive mode

## Goal

Keep the existing single-task, JSON Lines mode for machine-readable event
inspection, and add an opt-in terminal conversation mode without losing the
full assistant and tool output.

## Command-line interface

- The existing required `<task>` argument remains the default, one-shot mode.
- `--interactive` starts a REPL instead. In this mode `<task>` is not
  required.
- `/exit`, `/quit`, or end-of-file ends the REPL.
- `--config` continues to replace the embedded YAML configuration as a whole.

## Conversation execution

The REPL owns a `[]*schema.Message` history. Each non-empty user line is
appended as a user message and submitted to the same DeepAgent runner. The
complete messages returned by the agent, including tool messages, are appended
to history so that the following turn has the same context.

The stored history must use complete messages, never stream chunks. This avoids
duplicating partial content and preserves tool-call metadata.

## Output

One-shot mode continues to emit JSON Lines to stdout. JSON requires a newline
inside a string to be encoded as `\\n`; replacing it with an actual newline
would invalidate the one-record-per-line contract. `json.MarshalIndent` would
also keep the string escape and would make the surrounding record multiline.

Interactive mode uses a separate text renderer instead of JSON Lines:

- assistant chunks are written directly to the terminal, so newline characters
  render as newline characters;
- a completed assistant message ends the current rendered response;
- tool calls and tool results receive explicit labels and render their complete
  content; and
- diagnostics remain structured `slog` JSON on stderr.

## Code boundaries

`main` selects one-shot or interactive operation after Kingpin parsing.
Reusable setup creates the configuration, model, backend, agent and runner.
Separate event consumers handle JSON Lines and interactive rendering. Comments
are added where the behavior is non-obvious: JSON escaping, stream completion,
and history persistence.

## Tests

- Kingpin-independent helpers verify REPL command recognition.
- An interactive renderer test verifies an assistant message containing a real
  newline is written as multiline terminal text.
- A history collector test verifies only completed messages are retained.
- Existing JSON Lines tests continue to prove that raw event output remains
  valid JSON.
