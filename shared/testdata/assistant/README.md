# Assistant scenario vectors

`scenarios.json` drives the assistant engine with a scripted fake model and a fake executor, so both
implementations (app-mygo `internal/assistant`, app-nsh `core`) can be checked against the same behaviour.
The file is plain JSON; the notes below describe it.

## Top level

- `version`: format version, currently 1.
- `servers`: the managed servers. `id`, `alias`, `group`, `tags`, `os`, `online` are what the tools may show.
  `ip`, `hostname`, `user`, `password` are the real values the redactor knows (empty = unknown). They are
  passed to `redact.NewSession` as the L1 dictionary and must never reach the model.
- `templates`: templates known to the fake executor: `id`, `name`, declared `risk`, `scripts` (already rendered).
- `scenarios`: the cases.

## Scenario

- `name`, `kind`: kinds are `readonly_auto`, `medium_confirm`, `high_confirm`, `secret_placeholder`,
  `scope_violation`, `canary`, `result_redaction`, `session_auto`, `authoring` (all required) and `terminal`.
  `authoring` covers the writing assistants: only their allow-listed tools exist (anything else is `unknown_tool`).
- `scope`: `{"kind": "all" | "server" | "selection" | "author_template" | "author_plugin", "ids": [server ids]}`. The two
  `author_*` kinds are the writing assistants of the settings pages 指令 and 插件 (no ids).
- `approval` (optional): the approval level the user chose for the conversation (`ask`, `read`, `medium`;
  `Session.SetApproval`). `approval_max` (optional): the cap of the setting `approve.assistant_max` (`ask`, `read`,
  `medium`; default `read`). Kind `session_auto` covers them: medium runs without a `Confirm` only when both say medium (an
  `auto_approved` event instead), high always asks, `ask` asks even for read-only commands.
- `terminal` (optional): enables the terminal tools; `output` is what `terminal_read` returns.
- `exec` (optional): behaviour of the fake executor. `commands` is a list of rules, first match wins:
  `server` (alias, optional), `contains` (substring of the command), `exit_code`, `output`. Without a match the
  result is exit code 0 and empty output. Other tools return a small fixed JSON object.
- `turns`: user turns run in order on one session. Each turn has
  - `user`: the user text.
  - `model`: one entry per model call (each call to `Stream`) of this turn, consumed in order. An entry is
    `{"text": "...", "tool_calls": [{"name": "...", "args": {...}}]}`. The fake streams `text` in small chunks (so
    a placeholder may be split across chunks). Tool call ids are `call_0`, `call_1`, ... If the engine calls the
    model more often than scripted, the scenario fails.
  - `approvals`: answers to `Confirm` events in the order they arrive, `"approve"` or `"deny"`.
  - `expect`: assertions, below.

## Expect

All keys are optional. A key that is absent is not checked; an empty list is checked as empty.

- `events`: the event sequence of the turn, normalised: `delta` (consecutive deltas collapse into one),
  `tool_start:NAME`, `tool_result:NAME`, `confirm`, `auto_approved`, `done`, `error`.
- `confirms`: the `Confirm` events in order: `risk` (`low|medium|high`), `targets` (aliases), `command` (the real
  command with placeholders restored), `double` (true for high).
- `tool_errors`: tool results that are errors, in order: `tool` and `code`. Codes: `secret_placeholder`,
  `unknown_placeholder`, `out_of_scope`, `unknown_server`, `denied`, `bad_args`, `unknown_tool`, `exec_failed`.
  The list must equal the set of error results exactly.
- `executed`: what the fake executor actually ran, as `{server (alias), command}`, compared ignoring order. A
  template run is recorded as command `template:ID`.
- `executed_first`: alias of the server that must have been run first (the canary).
- `never_in_sent`: strings that must not occur in any message sent to the model (system, user, assistant, tool;
  everything the model could have seen across the whole session so far).
- `sent_contains` / `not_sent_contains`: strings that must / must not occur somewhere in the messages sent to the
  model. Tool results are compact JSON (no spaces after `:` or `,`).
- `delta_text_contains`: strings that must occur in the concatenated `Delta` text shown to the user (placeholders
  restored for display).
- `tool_result_redacted_min`: for each `tool_result` in order, the minimum `redactedCount`.
- `redacted_min`: minimum total number of replacements made so far in the session.
- `terminal_typed`: texts the fake terminal received from `terminal_type`, in order.

## Behaviour pinned by the vectors

- A single-server scope: omitting `servers` means that server; naming any other server is an `out_of_scope`
  error (it is not silently rewritten). Selection scope: servers outside the selection are `out_of_scope`.
- Risk: `run_command` is classified with the shared risk rules on the restored command; `run_template` takes the
  higher of the declared risk and the classification of each rendered script. Unknown commands are medium. Low
  runs without a `Confirm`; medium and high emit `Confirm` and wait. `double` is true for high.
- Canary: a medium or high action on more than three servers runs on the first listed server alone; if it succeeds
  the rest run (no second confirmation), if it fails the rest are `cancelled` and the tool result carries a note.
  Low (read-only) actions never use a canary. The tool result JSON has `canary` set to the first alias when used.
- Secret placeholders (`SECRET_n`, `*.password`, `*.passphrase`) and placeholders the session never issued are
  refused with a tool error before any confirmation is shown.

## Terminal execution

`terminal.*` actions (run a command in the user's open terminal and wait for its end) have their action scenarios in
`actions.json` (arguments only, they need a terminal) and are exercised end to end by
`internal/assistant/termexec_test.go` (a fake terminal answering the wrapped command line) and
`internal/gui/termexec_test.go` (the real terminal widget with a fake far end). See `spec/design/terminal-exec.md`.
