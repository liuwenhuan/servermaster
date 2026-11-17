# ServerMaster plugins: specification (api: 1)

A **plugin** adds a group of **actions** to ServerMaster. Every action is registered like the app's own actions, so the assistant, MCP and the CLI can call it, and it goes through the same risk levels, approval cards, audit log and secret masking. A plugin is not "arbitrary code inside the app": what it can do is fixed by its manifest.

There are two ways to run an action:

| runtime | what happens | when to use it |
|---|---|---|
| `http` (default, **recommended**) | The manifest describes HTTP requests with templates. **The app sends the requests itself; no code of the plugin runs.** The manifest and its permissions can be read and checked in full. | Any service with an HTTP API (Cloudflare, GitHub, a panel, a webhook ...). |
| `process` | The plugin ships a program or script. The app starts it for each call, writes one JSON request to its stdin and reads one JSON response from its stdout. | Only when the work cannot be written as requests: a local tool, a protocol that is not HTTP, heavy data processing. **Third-party code: the app cannot limit what it does.** |

Rule for authors (and for the assistant): **if it can be written as `http`, do not use `process`.**

The machine-readable form of the manifest is `plugin-manifest.schema.json` (generated from the same Go types the app parses with, so it cannot drift). The examples in `plugin-examples/` and the official Cloudflare plugin (`internal/plugin/builtin/cloudflare`) are checked by the same linter and tests as every other plugin, so they stay correct. **Cloudflare is the official built-in example**: read it for a complete, realistic plugin (bearer token, several accounts, multi-step zone lookup, pagination, previews, GraphQL).

Workflow of an author: read this spec (assistant: `plugin.schema`) -> write `plugin.yaml` -> `plugin.validate` / `plugin lint` -> write fixtures in `tests/` and run `plugin test` -> `plugin pack` (person) or `plugin.submit` (assistant; the user confirms the import in the chat).

## 1. Package layout

```
myplugin/
  plugin.yaml          manifest (the only required file)
  README.md            description for people (optional)
  icon.svg             icon, up to 32 KB, no scripts (optional; icon.png also works)
  i18n/en.json         English translations (optional)
  tests/*.yaml         fixtures: fake server answers + expectations (section 12)
  run.py ...           only for runtime: process: the program(s)
```

A package is that directory as `.zip` or `.tar.gz` (one top-level directory with the same files is fine). Limits: declarative plugins up to 5 MB packed and unpacked and 200 files; plugins that carry executable files up to 50 MB. Paths with `..`, absolute paths, drive letters and symbolic links are refused. Allowed file types of a declarative plugin: `yaml`, `yml`, `json`, `md`, `txt`, `svg`, `png`; **any other file (programs, scripts, libraries, a file with the executable bit) makes the plugin "dangerous"** (section 10) and is shown to the user on import.

## 2. Manifest header

```yaml
api: 1
id: cloudflare
name: Cloudflare
version: 1.0.0
description: 通过 AI 助手查看和配置 Cloudflare。
author: ServerMaster
homepage: https://developers.cloudflare.com/api/
license: MIT
min_app: 1.2.0
profiles: multiple
runtime: http
```

| field | | meaning |
|---|---|---|
| `api` | required | Must be `1`. A manifest with another value is refused ("needs a newer app"). |
| `id` | required | 2 to 32 characters: lower-case letters, digits, hyphens, starting with a letter. It is the **domain of the actions**: the action `dns_list` of `cloudflare` is `cloudflare.dns_list`. It cannot be the domain of an app action (`server`, `template`, `plugin`, `settings`, `file`, ...; the linter says `id.reserved`), and a user package cannot take the id of a built-in plugin. |
| `name` | required | Shown in the list. |
| `version` | required | Semantic version `1.2.3` (pre-release suffix allowed). An update must have a different version. |
| `description` | recommended | One or two sentences. |
| `author`, `homepage`, `license` | optional | Self-declared; the app shows them marked "not verified". |
| `min_app` | optional | Oldest app version that can run the plugin (semantic version). |
| `profiles` | optional | `multiple` (default): the user can keep several accounts (profiles) of the plugin, each with its own settings and secrets. `single`: exactly one. |
| `runtime` | optional | `http` (default) or `process`. |
| `third_party_code` | optional | `true` when the plugin downloads or runs code at run time that is not in the package. Needs `third_party_sources`. |
| `third_party_sources` | with the flag | List of `https://` addresses the code comes from. Shown to the user before importing. |
| `sandbox` | optional | `none` or `strict`. Reserved: where `bwrap` exists the app may isolate network and file system of a process plugin. Today it only adds a note; do not rely on it. |

Then the sections `permissions`, `settings`, `auth`, `healthcheck` and `actions`.

## 3. Permissions

Everything the plugin may touch is declared, and the user sees the list when importing and enabling. **What is not declared does not exist**: no local files, no commands, no servers of the user, no other settings.

```yaml
permissions:
  network:
    - api.cloudflare.com
  secrets: [api_token]
  process: false
```

- `network`: host names (`host` or `host:port`; without a port only 443). No scheme, path, wildcard or IP address. Every request must go to one of them (https only). The linter warns about a host nobody uses.
- `secrets`: keys of the `settings` of type `secret` that the plugin uses. A secret that is not listed here is an error; one that is listed and unused is a warning.
- `process`: `true` when some action has `run: process` (required then, and then the plugin is dangerous).

### Network checks and the proxy

Whatever the manifest says, the engine enforces: https only, only declared hosts, no IP literals, redirects only to the same host (re-checked at every redirect), at most 2 MB per answer, 30 s per request. Before sending, it resolves the host name locally and refuses the request if **any** result is a private, loopback, link-local (including the cloud metadata address), CGNAT, multicast or reserved address.

When the app uses a proxy (by default it follows the system proxy), the requests of a declarative plugin go through the proxy. The local checks above still run before sending, but **the proxy resolves and connects to the target itself**, so the engine cannot dial the address it checked, the proxy's resolution may differ from the local one, and DNS rebinding on the proxy side is **not** covered (residual risk). Without a proxy the engine dials exactly the addresses it checked. Authors must not assume a stronger guarantee than this, and should tell users who need one to run without an untrusted proxy.

## 4. Settings

The settings page is built from this list: one field per entry, per profile.

```yaml
settings:
  - key: api_token
    label: API 令牌
    type: secret
    required: true
    help: |
      Markdown shown on the settings page: where to create the token, which permissions to give it ...
  - key: default_account
    label: 默认账户名称
    type: string
```

| key | meaning |
|---|---|
| `key` | Lower-case letters, digits, underscores. Used as `{{settings.key}}` / `{{secret.key}}`. |
| `label` | Field label. |
| `type` | `string`, `secret`, `bool`, `int`, `choice`. |
| `required` | The plugin cannot be enabled (and its actions fail with `plugin_not_configured`) while a required setting of the default profile is empty. |
| `default` | Not for `secret`. Must fit the type (`choice`: one of `choices`). |
| `choices` | For `choice`. |
| `help` | **Deployment instructions** in Markdown: shown in the settings page next to the field. For every `secret` write: where to create it, the **exact permissions** it needs (a table "what you want to do -> permission" is ideal), the resource scope to choose, IP filter and expiry advice, "shown only once", where it is stored, how to revoke it. The linter warns when a secret has no `help`. |

A `secret` is stored only in the system keychain (key `plugin:<id>:<profile>:<key>`), never in a file, the database, the log, the audit trail or the assistant's context. The plugin never reads it: the engine puts it into requests (section 5) or, for a process plugin, into the request JSON of an action that lists it.

## 5. Authentication: `auth`

```yaml
auth:
  - host: api.cloudflare.com
    header: Authorization
    value: "Bearer {{secret.api_token}}"
```

For each request to `host` the engine sets `header` to the rendered `value`. `{{secret.x}}` and `{{settings.x}}` (non-secret) are allowed here and **`{{secret.x}}` is allowed nowhere else**: using it in a URL, a query, a body, a header or a `describe` is the error `secret.outside_auth`. Credential headers (`Authorization`, `Cookie`, `Proxy-Authorization` ...) cannot be set in `request.headers` either; they only come from `auth`. The credential is added only for the declared host, so a redirect to another host never carries it. The headers of an optional credential that is not set are left out.

## 6. Connection test: `healthcheck`

```yaml
healthcheck:
  request: { method: GET, url: https://api.cloudflare.com/client/v4/user/tokens/verify }
  expect: { path: result.status, equals: active }
```

The "test connection" button runs this one read-only request (GET or HEAD) for the chosen profile. `expect.path` is a path into the JSON answer; with `equals` the value must be equal, without it the path must exist. A plugin without a healthcheck cannot be tested; always provide one when the API has a harmless "who am I" endpoint.

Optional, for services where one endpoint does not fit every credential, and to tell the user more than "it works":

```yaml
healthcheck:
  request: { url: https://api.cloudflare.com/client/v4/user/tokens/verify }
  expect: { path: result.status, equals: active }
  fallback:                      # tried in order while the checks before were answered with an HTTP error
    - request: { url: https://api.cloudflare.com/client/v4/zones, query: { per_page: 1 } }   # or missed expect
      expect: { path: success, equals: true }
      note: 用户令牌校验接口不认这个令牌（账户令牌会这样），但用它列出域名成功，令牌可以使用。
  details:                       # after a passing test, one line "label: value" each
    - label: 令牌能看到的域名数量
      request: { url: https://api.cloudflare.com/client/v4/zones, query: { per_page: 1 } }
      path: result_info.total_count
```

- `fallback`: read-only checks tried in order when the request (or the previous fallback) was answered with an HTTP error or missed its `expect`. The first that passes makes the test pass and its `note` is shown, with what the earlier checks answered. A network error stops at once (another endpoint of the same host does not help).
- `details`: read-only requests made after a passing test; each adds the line `label: value at path`. A detail that fails shows the error in its line and does not fail the test.
- A failing test shows, for each check, the path of its address and the service's answer: status, message, the first message of an `error_chain` and the error `code` when the answer has them.
- `note` and `label` are user texts: give them an English entry in `i18n/en.json`.

## 7. Actions

```yaml
actions:
  - name: dns_list
    summary: List DNS records of a zone, optionally filtered by type.
    describe: 查看 {{params.zone}} 的 DNS 记录
    risk: low
    params:
      - { name: zone, type: string, required: true, desc: "Domain name, for example example.com." }
      - { name: type, type: choice, choices: [A, AAAA, CNAME, MX, TXT], desc: "Record type filter." }
    steps:
      - id: z
        request:
          url: "https://api.cloudflare.com/client/v4/zones"
          query: { name: "{{params.zone}}", per_page: 1 }
        pick: result.0
        when_not_found: { error: "找不到域名 {{params.zone}}" }
      - id: r
        request:
          url: "https://api.cloudflare.com/client/v4/zones/{{steps.z.id}}/dns_records"
          query: { type: "{{params.type}}" }
        paginate: { page_param: page, per_page_param: per_page, per_page: 100, max_pages: 5, total_pages: result_info.total_pages }
    result:
      from: steps.r.result
      fields: [id, type, name, content, ttl, proxied]
      limit: 300
```

| field | | meaning |
|---|---|---|
| `name` | required | Lower-case letters, digits, underscores; unique in the plugin. |
| `summary` | required | **English**, one sentence: what the model reads to decide when to call the action. Say what it returns, and mention the order to use actions in ("use zones first to find the exact name"). |
| `describe` | required | **Chinese** one line, a template over `{{params.x}}`: what the user reads on the approval card ("在 example.com 新增 A 记录 www -> 1.2.3.4"). The app appends the profile ("（配置档：x）") and, for process actions, "（第三方代码）". Write it so the user can see exactly what will happen, with the real values. |
| `risk` | optional | `low`, `medium`, `high` (section 8). |
| `params` | optional | At most 30. Section 7.1. |
| `run` | optional | `http` (default) or `process`. |
| `steps` | for `http` | 1 to 10 requests run in order. Section 7.2. |
| `preview` | optional | Read-only requests that fetch the real objects a change will touch (section 9). |
| `result` | recommended | What the caller gets (section 7.4). |
| `process` | for `process` | How to start the program (section 11). |

When the plugin has `profiles: multiple` the app adds the optional parameter **`account`** (the profile name) to every action by itself; leaving it out uses the default profile. Do not declare `account` (or `op`) yourself.

### 7.1 Parameters

```yaml
params:
  - { name: ttl, type: int, default: 1, min: 1, max: 86400, desc: "Time to live in seconds; 1 means automatic." }
```

| key | meaning |
|---|---|
| `name` | Lower-case letters, digits, underscores. Used as `{{params.name}}`. |
| `type` | `string`, `int`, `number`, `bool`, `choice`, `strings` (list of strings), `object`. **No `secret` type**: secrets are settings the user fills in; the assistant is never asked for one. |
| `desc` | English, one sentence, tells the model what to pass (examples help). |
| `required` | A missing required parameter stops the call. |
| `default` | Used when the model does not pass the parameter. Must fit the type. |
| `choices` | For `choice`: the allowed values. Use it for every closed set; it is checked by the app. |
| `min`, `max` | For `int`/`number`: the range. |
| `max_len` | For strings: the length. |
| `pattern` | Regular expression (Go syntax) the string must match. **It is not anchored: write `^...$` to require the whole value** (without anchors `abc` matches `xxabcxx`). **Use it for everything that goes into a URL path** (ids, names). |

### 7.2 Steps and requests

```yaml
steps:
  - id: z                       # lower-case letters, digits, underscores; unique in the action
    request:
      method: POST              # GET (default), HEAD, POST, PUT, PATCH, DELETE
      url: "https://api.example.com/v1/things/{{params.id}}"
      query: { limit: 10, q: "{{params.q}}" }
      headers: { X-Trace: "{{account}}" }
      body: { name: "{{params.name}}", enabled: "{{params.enabled}}" }
    pick: result.0              # optional: the value of the step becomes this path of the answer
    when_not_found: { error: "没有找到 {{params.id}}" }
    paginate: { ... }           # optional, GET only
    error_path: errors.0.message
```

- **`url`** must begin with `https://` and a **literal host** that is in `permissions.network`; templates are allowed only after the host. Values inserted into the URL are percent-escaped: a parameter cannot add `/`, `..`, `?` or `#`.
- **`query`**: a map; a value is a literal (number, bool, text), a template, or a list (repeated key). An optional parameter that was not given **leaves the key out**.
- **`headers`**: extra headers; never credentials (section 5) and no line breaks.
- **`body`**: a JSON structure (map, list, text, number, bool); every string in it is a template. A string that is **exactly one `{{...}}`** keeps the type of the value (an `int` stays a number, a `bool` a boolean, a `strings` parameter a list, an `object` an object); a field whose single value is missing is **left out**, so optional parameters are never sent as empty. Keys are literal. A GET or HEAD has no body. A body that is a plain string is sent as it is. JSON bodies get `Content-Type: application/json` unless you set it.
- **`pick`**: a path (`result.0.id`) into the answer. The value of the step (`{{steps.<id>}}`) becomes that part; without `pick` it is the whole answer. A path is made of object keys and list indexes separated by dots.
- **`when_not_found`**: with `pick`, an empty value (missing, null, empty text, empty list or object) stops the action with this error (a template; shown to the user and the model). Use it for "find by name" steps, so that a wrong name does not reach the next request as an empty value.
- **`error_path`**: where the error message is in a failing answer (default: it tries `errors.0.message`, `error.message`, `message`, `error`, `detail`). A non-2xx status stops the action with an error that has the status and this message (secrets removed).
- Each step sees the **earlier** steps as `{{steps.<id>.<path>}}` and the preview steps of the same action.
- At most 10 steps per action, 50 requests in all (pages included), answers up to 2 MB, a request timeout of 30 s, and 120 requests per minute per plugin; the app stops the action when a limit is hit.

### 7.3 Pagination

```yaml
paginate: { page_param: page, per_page_param: per_page, per_page: 100, max_pages: 5, total_pages: result_info.total_pages }
```

Only for GET. The engine fetches page 1, 2, ... (query `page_param` = page number, `per_page_param` = `per_page`), takes the list at `items` (default `result`) of each answer, and joins the lists back into the first answer, so `pick`/`result` work as if there were one big answer. It stops after `max_pages` (1 to 20, default 5), at an empty page, at the page given by `total_pages` (a path to the page count in the answer), or, without `total_pages`, at a page shorter than `per_page`. `per_page` is 1 to 1000 (default 100). Results are cut by `result.limit`, so a big list does not fill the model's context.

### 7.3b Filtering a list on this side: `filter`

```yaml
- id: a
  request: { url: "https://api.cloudflare.com/client/v4/zones" }
  paginate: { page_param: page, per_page_param: per_page, per_page: 50, max_pages: 4, total_pages: result_info.total_pages }
  filter:
    paths: [account.id, account.name]          # compared with value, case-insensitive
    value: "{{settings.default_account}}"      # empty: keep everything
    show: account.name                         # listed when nothing matches
    error: "默认账户「{{settings.default_account}}」没有匹配到"
    unique: account.id                         # the kept items must share one value here...
    ambiguous: "令牌能看到多个账户，请填默认账户"  # ...or the step fails with this
  pick: result.0.account.id
```

Use it for a choice the user types in the settings (an account name, part of it, an id) that the service would only match exactly and case-sensitively: such a server-side filter returns an empty list without a word when the user's text differs in case or is only part of the name. The list at `items` (default `result`) is filtered after pagination and before `pick`: items where a field of `paths` equals the value (ignoring case) win; without one, items where the value is contained are kept. When the list is not empty and nothing matches, the step fails with `error` followed by the distinct values of `show` ("。可选：a、b"), so the user can correct the setting. With `unique`, kept items with more than one value there fail with `ambiguous` and the choices. An empty list passes through (explain it with `when_not_found` or `result.empty`). `error` and `ambiguous` are user texts (English in `i18n/en.json`). A healthcheck `details` entry may have the same `filter`, and `distinct: field` shows the distinct values of a list at `path` instead of the value itself.

### 7.4 Results

```yaml
result:
  from: steps.r.result          # steps.<id>[.path]
  fields: [id, name, plan=plan.name, account=account.name]
  limit: 100
  summary: "共找到记录"
  empty: "令牌能看到 0 个域名：请检查令牌的资源范围"
```

- `from`: where the result comes from. **Keep only what the model needs**: the answer of an API is large, and everything returned goes into the context.
- `fields`: the fields to keep, each a path (`id`, `plan.name`) or `name=path` to rename (`plan=plan.name`). A list item or the object is reduced to them; a path that is not there is left out. Without `fields` everything under `from` is returned.
- A **list** comes back as `{"count": n, "truncated": bool, "items": [...]}`, cut at `limit` (default 200, at most 1000) and at about 60 KB. An **object** comes back as the object. A missing value gives `{}`. An action without `result` returns `{"ok": true}`: acceptable for a change, not for a read.
- `summary`: optional one-line template for the user ("共 12 条" is generated if you give none).
- `empty`: optional template used instead of the summary when the list is empty; it also goes into the data as `note`, so the assistant reads it. Say why the list may be empty and what to check (permissions of the key, a filter setting) — an empty list is otherwise read as "the plugin cannot read anything".
- The result and every error are scrubbed: any secret value of the profile that appears in them is replaced by `***`.

## 8. Risk levels (enforced by the app)

| methods in `steps` | lowest `risk` |
|---|---|
| only GET / HEAD | `low` (read-only: no approval card, still audited) |
| POST / PUT / PATCH | `medium` |
| DELETE | `high` |
| `run: process` | `medium` |

`risk` may be higher than the floor (never lower: `risk.below_floor` is an error). Declare `high` for what is destructive or wide even though the method is gentle: purge the whole cache, change a firewall rule, delete data. Preview steps are read-only and do not raise the floor. The approval of an action follows the user's settings for its level (what is auto-approved is the user's choice); an action of a `process` plugin always says "third-party code" on its approval card.

A POST that only asks a question is still a POST, so it is at least `medium`, with one exception: a GraphQL query. Put `graphql_read: true` in the `request` of a POST whose `body.query` is a **literal** query (no `{{ }}` in it, no `mutation` or `subscription`; values go in `variables`, which may use templates). The engine then rates that step as read-only (`low`); the check code is `graphql.invalid`. The Cloudflare `analytics` action is an example.

## 9. Previews: approve the real object

For a change that destroys or overwrites something, show the object the user is approving.

```yaml
preview:
  title: 将被删除的 DNS 记录
  steps:
    - id: pz
      request: { url: "https://api.cloudflare.com/client/v4/zones", query: { name: "{{params.zone}}", per_page: 1 } }
      pick: result.0
      when_not_found: { error: "找不到域名 {{params.zone}}" }
    - id: pr
      request: { url: "https://api.cloudflare.com/client/v4/zones/{{steps.pz.id}}/dns_records/{{params.record_id}}" }
      pick: result
  show:
    from: steps.pr
    fields: [type, name, content, ttl, proxied]
steps:
  - id: d
    request: { method: DELETE, url: "https://api.cloudflare.com/client/v4/zones/{{steps.pz.id}}/dns_records/{{params.record_id}}" }
```

- Preview steps (1 to 5, GET or HEAD only) run **before** the user is asked. `show` turns the objects found into one line each (up to 20) on the approval card ("type: A · name: www.example.com · content: 1.2.3.4").
- The real steps can use the preview steps' values (`{{steps.pz.id}}`): the preview steps are not run twice.
- After the user approves, the app runs the preview again; **if the lines differ the action stops** ("the object changed after approval"). So what is approved is what is changed.
- Give a preview to every `DELETE`, and to anything that overwrites (the linter warns about a delete without one). A read-only action needs none.

## 10. Templates

Templates appear in `url` (after the host), `query`, `headers`, `body` strings, `describe`, `when_not_found.error`, `result.summary`, `auth.value`. There are no expressions, loops or functions.

| reference | meaning |
|---|---|
| `{{params.x}}` | A parameter of the action. |
| `{{steps.id}}` / `{{steps.id.path}}` | The value of an earlier step (or a part of it). Path segments: letters, digits, `_`, `-`; list indexes are numbers (`result.0.id`). |
| `{{settings.x}}` | A **non-secret** setting of the profile (`bool` and `int` keep their type). |
| `{{secret.x}}` | A secret of the profile. **Only in `auth`.** |
| `{{account}}` | The profile name. |
| `{{now}}`, `{{today}}` | The current time (RFC 3339, UTC) and date (`YYYY-MM-DD`, UTC). |

Filters, with `|`: `urlencode` (percent-encode, for text you put in the middle of a value), `json` (the value as JSON text: needed to put a list or object into text), `lower`, `upper`, `default:"text"`, and for `now`/`today` `add_days(N)` / `add_hours(N)`, where `N` is an integer constant, or `params.x` / `settings.x` (an integer; negative with `-params.x`), with a fallback `params.x ?? 7` (range +-3650 days / +-87600 hours). The filter `epoch_ms` (alias `unix_ms`) turns a time or date into Unix milliseconds, a number when the hole is a whole body value: `{{now|add_hours(-params.hours ?? 1)|epoch_ms}}`. Example: `{{today|add_days(-params.days ?? 7)}}`; declare `days` as an optional `int` parameter with `min`/`max`. Example: `{{params.type|lower}}`, `{{params.hosts|json|default:"none"}}`.

A hole that has no value (an optional parameter not given, an unset setting) is an error in a URL path or in text, **except** where it is a whole `query` value or a whole `body` value: there the key is left out. A `query` value that renders to an empty or blank string (a parameter passed as `""`, a setting left blank) is left out too, so `?name=` is never sent. To give a fallback use `default:"x"`. A list or object cannot be put into text without `|json`.

## 11. Process plugins (`runtime: process`)

Use only when `http` cannot do the job. The app has **no sandbox**: the program runs with the user's rights and can read and write the user's files and use the network. That is why importing and enabling it needs the user's explicit risk confirmation (section 13).

```yaml
api: 1
id: hello-process
name: Hello (process)
version: 1.0.0
runtime: process
permissions: { process: true }
actions:
  - name: greet
    summary: Greet someone from a local script.
    describe: 运行本地脚本向 {{params.who}} 问好
    risk: medium
    run: process
    params:
      - { name: who, type: string, required: true, desc: "Name to greet." }
    process:
      command:
        default: [python3, run.py]
      timeout_s: 30
```

- `process.command`: argv by platform: `linux`, `darwin`, `windows` or `default`. `argv[0]` is a bare interpreter name (`python3`, looked up in PATH) or a **relative path inside the plugin** (`bin/tool`); no absolute paths, no `..`, **no templates**: the parameters reach the program in the request JSON, never on the command line.
- `timeout_s`: 1 to 600, default 60. On timeout or when the plugin is disabled the whole process group is killed.
- `process.secrets`: the secrets (declared in `permissions.secrets`) handed to the program in the request. Nothing else is.
- Environment: only `PATH`, `HOME` (the plugin's data directory), `TMPDIR`, `LANG`, `VPSM_PLUGIN_ID`, `VPSM_PLUGIN_API`. The app's environment is not inherited. Working directory: the plugin directory. Writable data directory: `<config dir>/vpsmaster/plugin-data/<id>/`.
- The risk floor is `medium`. A process action cannot have `steps` or `preview`.

### Protocol

The app writes **one JSON document** to the program's stdin and closes it:

```json
{"api":1,"plugin":"hello-process","action":"greet","profile":"default",
 "params":{"who":"Ada"},"settings":{"greeting":"Hello"},"secrets":{}}
```

- `params`: the parameters (typed as declared; defaults applied).
- `settings`: the non-secret settings of the profile.
- `secrets`: only the keys listed in `process.secrets`.

The program writes **exactly one JSON document** to stdout and exits with status 0:

```json
{"ok":true,"result":{"message":"Hello, Ada"}}
```

```json
{"ok":false,"error":"给用户看的一句话：为什么失败"}
```

- `result`: any JSON. It is what the caller gets (an action that returns no `result` gives `{"ok": true}`). Keep it small: up to 4 MB, but it all enters the model's context.
- `error`: shown to the user and the model; written for people.
- Anything else on stdout, a second document, or output over 4 MB is a protocol error and the run fails. stderr is collected into the log (limited); do not print secrets there. A non-zero exit without a valid response is an error that shows the end of stderr.
- The response field `preview` is reserved and ignored in api 1.
- Secret values that appear in the result, error or stderr are replaced by `***`.

## 12. Tests: `tests/*.yaml`

Fixtures run the actions of the plugin against **fake answers**; no real network is used. `plugin test <dir>` (and the test suite for built-in plugins) runs every file. A plugin should have tests for: every action's success path, the "not found" and permission errors (403), rate limiting (429), and pagination. Assert the **requests** the plugin sends (method, path, query, body), that the **authorization header is injected** and that it **never appears in the result**.

A file is one case, or a list of cases under `cases:`. A case runs **one action** through the real compiled action (parameters, risk, approval, previews, result mapping, scrubbing), with the HTTP layer replaced by a scripted fake service:

```yaml
name: dns_list finds the zone first          # optional, defaults to the action name
action: dns_list                              # an action of this plugin (without the id)
params: { zone: example.com, type: A }        # what the caller passes
now: "2026-11-13T10:00:00Z"                   # optional: the clock of the case ({{now}}, {{today}})
account: work                                 # optional: the profile to use (also list it in profiles)
profiles: [default, work]                     # optional: the profile names that exist (default: [default])
settings: { default_account: "" }             # non-secret settings of the profile
secrets: { api_token: tok_test_123 }          # FAKE secret values; they must never come back in any output
http:                                         # the fake service: the first route that matches answers
  - request:
      method: GET
      url: https://api.example.com/v4/zones   # no query; a trailing * means "starts with"
      query: { name: example.com }            # must be contained in the request's query
      headers: { Authorization: "Bearer tok_test_123" }   # must be contained: proves auth is injected
      body: { ... }                           # must be contained (subset match) in the JSON body
    respond:
      status: 200                             # default 200
      body: { result: [ { id: z1 } ] }        # a JSON structure; or `raw:` for text sent as it is
      headers: { Retry-After: "30" }
expect:
  result: { count: 1 }                        # contained in the result (objects: subset; lists: same length, items contained)
  summary: "共 1 条"                          # contained in the result summary
  requests: 2                                 # how many requests the service got
  calls: ["GET https://api.example.com/v4/zones", "GET https://api.example.com/v4/zones/z1/dns_records"]
  risk: low                                   # the action's risk for these params
  describe: "查看 example.com"                # contained in the approval text
  objects: ["name: www.example.com"]          # each contained in a line of the approval preview
  error: "403"                                # the call must fail and the error contain this
```

- A request no route answers gets status 599 and the case fails with the reason for each route ("query name is missing").
- **Every case is checked for leaks**: the fake `secrets` must not appear in the result, the error, the approval text, the preview or the audit line.
- A call above read-only is sent to a test approver that approves it; the case fails if an action of risk above `low` was not sent for approval.
- For a `process` action use `process: { ok: true, data: { ... } }` (or `ok: false, error: "..."`) instead of `http:` and `expect.proc_params` to check the parameters the program receives. The program itself is not started in these tests.
- Pagination: give one route per page (`query: { page: 1 }`, `query: { page: 2 }`); the engine adds `page` and `per_page` itself.
- Expected failures worth a case: `error: "找不到域名"` (not found), `error: "403"` (permission), `error: "429"` (rate limited).

## 13. Third-party code and importing

A plugin is **dangerous** when it has `runtime: process`, an action with `run: process`, `third_party_code: true`, or carries executable files (programs, scripts, libraries, files with the executable bit). Everything else is a plain declarative plugin.

- **Declare honestly.** A plugin that downloads or runs code that is not in its package must say `third_party_code: true` and list the https addresses in `third_party_sources`. The user sees those addresses.
- **Import** (zip, tar.gz or an https git address, or a draft written by the assistant) always ends in a window; nothing is installed before the user confirms.
  - A plain plugin: a permission summary (hosts, secrets, actions and their risk, source).
  - A dangerous plugin: also the source (file name and SHA-256, git address and commit, or "AI assistant"), the author and homepage marked "not verified", the list of executables with their hashes, the third-party sources, the secrets it asks for, and the text: *"This plugin runs code on your computer as you. It can read and write your files, use the network and read the secrets it is given. The app cannot limit it. Import plugins only from sources you trust."* The user must tick **"I understand the risk and trust this source"** before the import button works.
- **Installed is not enabled.** The user enables a plugin on the settings page (a dangerous one asks again). Opening a plugin to MCP or the CLI is a separate switch per plugin (and a global one); both are off by default, and opening a dangerous plugin asks again.
- **Update** (importing the same `id` again): the new manifest is compared with the old. If the permissions grow (a new host, a new secret, a new `process` permission, an action with a higher risk, new executables) the user confirms again; otherwise it updates directly. The previous version is kept for rollback. A user package cannot replace a built-in plugin.
- **Export**: a plugin can be exported as a zip. The package holds the plugin only: **never** the user's settings or secrets. The app's "export configuration" can also carry installed plugins with their non-secret settings (and, in an encrypted export, their secrets); on import the user picks which plugins and which configurations to restore, and each package goes through the import rules again.

## 14. i18n

The manifest is written in Chinese (names, `describe`, `label`, `help`, error messages) except the fields the model reads (`summary`, parameter `desc`), which are English. English for the user interface goes into `i18n/en.json`: a flat JSON object that maps each Chinese text of the manifest to its English text (the app's own language-file shape `{"strings": {...}}` is accepted too):

```json
{
  "查看 {{params.zone}} 的 DNS 记录": "Show the DNS records of {{params.zone}}",
  "API 令牌": "API token"
}
```

- The texts that need an entry are the ones with Chinese characters in: `name`, `description`, setting `label` and `help`, action `describe`, `preview.title`, `preview.show.summary`, `result.summary` and the `when_not_found.error` of steps. A text without an entry is shown as written (the linter warns `i18n.missing`).
- A key must equal the manifest text exactly, including the `{{...}}` holes and the line breaks of a `help`; keep the holes unchanged in the translation.
- A YAML trap: ` #` inside an unquoted value starts a comment and silently cuts the text ("Issue #1" -> "Issue"). Quote any text that has ` #` or `: `.

## 15. Versions and compatibility

- `api` is the interface version. This document is api 1. A newer app keeps reading api 1; a manifest with a higher `api` than the app knows is refused with "needs a newer app". Fields may be added to api 1 in a compatible way; unknown fields in a manifest are errors (so a typo is never ignored).
- `version` is the plugin's own version. `min_app` protects against running on an app that lacks a feature the plugin needs.
- Keep action names and parameter names stable between versions: users' saved approvals, tokens and the assistant's habits refer to `<id>.<action>`.

## 16. Security requirements for authors

1. Ask for the **least** permission: only the hosts you call, only the secrets you use, the lowest risk the rules allow. Do not declare `risk: low` on a request that changes something (the app refuses it anyway).
2. A secret is a `secret` setting used in `auth`. Never ask for a secret as an action parameter, never write one into the manifest, a test, the README or an example.
3. Everything that goes into a URL path is a `string` with a `pattern` or a `choice`.
4. Return only the fields the model needs. Do not return tokens, cookies or personal data you do not need.
5. Give every destructive action `risk: high` and a `preview` that shows the real object.
6. Write `describe` so that the user sees the real values being changed.
7. Prefer `http`; use `process` only when you must, declare third-party code honestly, never download and run code without `third_party_code` and its sources, and never hide what a program does.
8. Do not try to read other plugins' settings, the user's files or the app's configuration: a plugin that does so is dangerous by definition, and the user is told.

## 17. Common errors (the linter's codes)

| code | meaning and fix |
|---|---|
| `api.unsupported` | `api` is not 1. |
| `id.invalid`, `id.reserved` | Id is not 2-32 characters of `a-z0-9-` starting with a letter, or it is an app action domain. |
| `version.invalid` | Not `1.2.3`. |
| `url.not_https`, `url.not_literal_https` | The URL must start with `https://` and a literal host. |
| `url.host_template` | A template before the first `/` of the URL: the host is literal. |
| `url.host_undeclared`, `auth.host_undeclared` | The host is not in `permissions.network`. |
| `network.host_invalid` | A scheme, path, wildcard or IP address in `permissions.network`. |
| `secret.outside_auth` | `{{secret.x}}` (or a secret setting) used outside `auth`. |
| `secret.undeclared`, `secret.not_a_setting` | A secret setting not listed in `permissions.secrets`, or the reverse. |
| `request.header_credential` | A credential header in `request.headers`: move it to `auth`. |
| `risk.below_floor` | `risk` lower than the methods allow (section 8). |
| `template.unknown_param`, `template.unknown_step`, `template.unknown_setting` | The reference does not exist (or the step comes later). |
| `template.root_not_allowed` | A reference used where it is not available (`steps` in `describe`, `secret` outside `auth`). |
| `template.syntax` | An unclosed `{{` or an unknown filter. |
| `param.secret` | A parameter of type `secret`: secrets are settings. |
| `param.reserved` | A parameter named `account` or `op`. |
| `preview.not_read_only` | A preview step that is not GET or HEAD. |
| `paginate.method`, `paginate.per_page`, `paginate.max_pages` | Pagination on a non-GET, or numbers out of range. |
| `permission.process_missing` | `run: process` without `permissions.process: true`. |
| `runtime.mismatch` | `run: process` in a plugin that is not `runtime: process`. |
| `process.argv_template`, `process.path` | A template in the command line, or a path that is absolute or leaves the plugin. |
| `third_party.sources_missing`, `third_party.source_invalid` | `third_party_code` without https sources. |
| `action.conflict` | The plugin's action name `id.name` is already taken. |
| `files.executable`, `files.type`, `files.symlink`, `files.vcs`, `files.too_many`, `files.too_large` | Package problems: a declarative plugin has only yaml, json, md, txt, svg, png files, no links, no `.git`, at most 200 files and 5 MB. |
| `tests.invalid`, `tests.unknown_action` | A fixture that cannot be read, or that names an action that does not exist. |
| `i18n.invalid` | `i18n/en.json` is not valid. |
| warnings: `preview.missing`, `result.missing`, `help.missing`, `network.unused`, `secret.unused`, `readme.missing`, `tests.none`, `i18n.missing`, `i18n.missing_file` | Advice; fix them anyway. Info: `tests.action_untested`, `icon.missing`. |

## 18. Checklist before you submit

- [ ] `api: 1`, a unique lower-case `id`, a semantic `version`, `description` filled in.
- [ ] `runtime: http` unless a program is truly needed.
- [ ] `permissions.network` lists exactly the hosts used; `secrets` lists exactly the secrets used.
- [ ] Every secret setting has a `help` that says where to create it, which permissions it needs, which scope to choose, and where it is stored.
- [ ] `auth` is the only place with `{{secret.*}}`; no credential in `headers`, URLs, bodies or examples.
- [ ] A `healthcheck` exists (read-only).
- [ ] Every action has an English `summary` and a Chinese `describe` that shows the real values; every parameter has an English `desc`.
- [ ] `risk` is honest: reads `low`, changes `medium`, deletes and wide changes `high`.
- [ ] URL path parameters have a `pattern` or `choices`.
- [ ] Every delete and overwrite has a `preview` with the real object.
- [ ] Lists use `paginate` and `result.limit`; every `result` keeps only needed `fields`.
- [ ] Lookups by name use `pick` + `when_not_found` with a clear error.
- [ ] `tests/` covers success, not found, 403, 429 and pagination, and checks the auth header is sent and never returned.
- [ ] `plugin lint` (assistant: `plugin.validate`) shows no error and no warning you cannot justify.
- [ ] `i18n/en.json` has the English of every Chinese text (optional but expected).
- [ ] `README.md` says what the plugin does, what it needs, and what was **not** verified against the real service.
- [ ] Third-party code, if any, is declared (`third_party_code`, `third_party_sources`) and explained in the README.
