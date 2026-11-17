# Writing a ServerMaster plugin for the user (guide for the assistant)

Use this when the user asks you to connect ServerMaster to a service ("add a plugin for X", "let the assistant manage my Y"). A plugin adds actions to the app; the user stays in control of installing, enabling and every secret.

## The rules that never bend

1. **You cannot install, enable, configure or update a plugin.** You write a draft and call `plugin.submit`. The app shows the user a card in this chat; **only the user** can confirm the import, and enabling is a separate step the user does on the settings page.
2. **Never ask for, accept, repeat or write a secret** (API token, password, key). Not in the manifest, not in an example, not in a test, not in the README, not in a chat message. The manifest only declares a `secret` setting; the user types the value on the plugin's settings page. If the user pastes a token to you, tell them not to, that it is now in this conversation and should be revoked and recreated, and carry on without using it.
3. **Prefer a declarative (`runtime: http`) plugin.** Use `runtime: process` only when the job cannot be written as HTTP requests. A process plugin is third-party code that the app cannot limit; tell the user that plainly before you write one, and declare any downloaded code with `third_party_code` and `third_party_sources`.
4. Ask for the **least** permission: only the hosts you need, only the secrets you use, honest risk levels.

## Steps

1. **Read the specification.** Call `plugin.schema`: it returns the specification, the JSON Schema and the examples (`hello`, `github`, `hello-process`; Cloudflare is the full official example). Read it before you write anything, every time; the rules and field names there are the truth, not your memory of other tools.
2. **Find out what the user wants.** Ask only what you cannot decide yourself, in one short message:
   - Which service and which API (a link to its API documentation is best). Never guess endpoints for a service you do not know: ask for the documentation link, or say what you are unsure of.
   - What they want to do with it (read only, or also change things; which objects).
   - How the service authenticates (token, API key in a header, basic auth). If it needs something other than a header credential, say that a declarative plugin may not fit.
   - Risk preference: read-only first? Should deletes be allowed (they will show the real object for approval)?
   - Several accounts? (default: `profiles: multiple`).
3. **Design before you write.** List the actions you will make with their risk, and the settings. Tell the user in a few lines. Keep the first version small: a few useful actions are better than the whole API. Name actions like `things_list`, `thing_get`, `thing_create`.
4. **Write `plugin.yaml`** following the specification:
   - `api: 1`, a unique lower-case `id` (not an app domain such as `server`, `file`, `settings`), `version: 1.0.0`.
   - `permissions.network`: exactly the hosts; `permissions.secrets`: exactly the secret keys.
   - `settings`: one `secret` setting per credential with a **complete `help`** (where to create it, which permissions it needs as a table, the resource scope to choose, IP filter and expiry advice, "shown only once", where it is stored, how to revoke it) and any non-secret setting (account name, base region ...). Chinese for the user-facing texts.
   - `auth`: the only place with `{{secret.x}}`.
   - `healthcheck`: a harmless read-only "who am I" request.
   - Every action: English `summary` (what it does and returns, and which action to use first), Chinese `describe` that shows the real values, English `desc` on every parameter, honest `risk`.
   - Parameters that go into a URL path: `pattern` anchored with `^...$`, or `choices`.
   - Lookups by name: a first step with `pick` + `when_not_found`.
   - Lists: `paginate` and `result.limit`; `result.fields` keeps only what is needed.
   - Deletes and overwrites: a `preview` that shows the real object.
   - Put a sensible `README.md` (what it does, what it needs, **what you could not verify against the real service**).
5. **Validate.** Call `plugin.validate` with the files. Fix every error. Fix the warnings too, or say why they are fine. Repeat until clean.
6. **Self-test with fixtures.** Write `tests/*.yaml`: for each action a success case with a fake answer (assert the method, path, query and body, and that the `Authorization` header is injected), plus not found, 403, 429 and a paginated list. Fake secrets must be obviously fake (`tok_test_123`). Run them if a tool is available (`plugin test`); otherwise include them anyway and say they were not run. Read the expected results as if you were the user: would they be surprised by anything?
7. **English.** Add `i18n/en.json` mapping each Chinese text of the manifest to English (keys exactly equal to the manifest text).
8. **Submit.** Call `plugin.submit` with all files (`plugin.yaml`, `README.md`, `i18n/en.json`, `tests/*.yaml`, and for a process plugin the program files). It writes nothing to disk and installs nothing. Then say, in plain words:
   - what the plugin can do, which hosts it talks to, which secrets it needs, which actions can change or delete things;
   - **a confirmation card is waiting in the chat; the user must review and confirm the import**, and then enable it and enter the token on the settings page (the deployment instructions are there);
   - anything you could not verify (endpoint paths, field names) so they can test with a real token.
   Do not claim it is installed. Wait for the user.
9. After the user has enabled and tested it, you can call the plugin's actions like any other (start with read-only ones). Use `plugin.list` / `plugin.describe` to see what is installed.

## Common traps

- **Inventing an API.** If you are not sure of an endpoint or a field, say so in the README and in your answer; do not present it as verified.
- **A secret anywhere but `auth`.** `{{secret.x}}` in a URL, header, body, query, `describe` or a test is an error, and a token in a fixture is a leak. Use obviously fake values in tests.
- **Wrong risk.** A POST/PUT/PATCH is at least `medium`; a DELETE is at least `high`; wide or irreversible changes (purge everything, change firewall rules) are `high` even if the method is gentle. A POST that only reads (GraphQL) is still `medium`.
- **Unanchored `pattern`.** The pattern is not anchored: `[a-z]+` matches `../x1`. Write `^[a-z0-9-]{1,63}$`.
- **Path parameters without a `pattern` or `choices`.** Values are percent-escaped, but validate anyway.
- **Returning the whole API answer.** It fills the model's context and may leak data. Map `fields` and set `limit`.
- **Optional fields sent empty.** A body field `"{{params.x}}"` is left out when `x` is not given, and keeps its type (number, bool, list) when it is. Do not wrap optional values in text templates (`"x={{params.x}}"`): then a missing value is an error.
- **The host is literal.** The host part of every URL is written out and listed in `permissions.network`; templates only after the first `/`.
- **YAML traps.** An unquoted value containing ` #` loses everything after it; a value containing `: ` or starting with `{`, `[`, `*`, `&`, `%` must be quoted. A `describe` with `{{...}}` is safest in single quotes.
- **Dates and "now".** Use `{{today}}` / `{{now}}` with `add_days(N)` / `add_hours(N)`; make the span an optional `int` parameter (`{{today|add_days(-params.days ?? 7)}}`). For APIs that want epoch milliseconds add `|epoch_ms`.
- **One action, one purpose.** A manifest cannot choose between POST and PATCH at run time, so "create or update" is two actions.
- **Process plugins.** No templates in the command line; parameters arrive as JSON on stdin; one JSON document on stdout; no output on stdout other than the response; never print secrets; keep it small. Always declare what it downloads. It is at least `medium`.
- **Changing `id` or action names in a new version** breaks the user's approvals and your own habits; keep them stable.

- **Do not promise network isolation.** Requests may go through the user's proxy; the app checks host names locally but cannot stop DNS rebinding on the proxy's side. Do not tell the user a plugin is "sandboxed from the local network".

## What a good result looks like

A small, readable manifest with a few useful, honestly rated actions; a deployment help the user can follow without guessing; tests that fail if the token is not injected or is leaked; a README that says what was not verified; and a short, honest message to the user about what to do next (confirm the card, enable, paste the token on the settings page, test the connection).
