# Cloudflare (official plugin)

Lets the AI assistant look at and configure Cloudflare: zones, DNS, cache, SSL and other zone settings, WAF custom rules, Workers, Pages, R2, tunnels, and traffic analytics. Declarative HTTP only: the app sends the requests, no code of the plugin runs. Host: `api.cloudflare.com`. Authentication: an **API token** (not the Global API Key), stored in the system keychain; several tokens = several profiles (accounts).

The settings page shows the deployment instructions (how to create the token, the permission table, scope, IP filter and expiry). The same text is the `help` of the `api_token` setting in `plugin.yaml`.

## Actions

| risk | actions |
| --- | --- |
| low (read) | `verify_token`, `accounts`, `zones`, `zone_get`, `settings_get`, `dns_list`, `dns_get`, `firewall_rules`, `workers_list`, `pages_projects`, `pages_deployments`, `r2_buckets`, `tunnels`, `analytics` |
| medium | `workers_logs` (read-only dry-run query, but a POST), `dns_create`, `dns_update` (preview), `purge_cache_urls`, `settings_set` (whitelist, preview), `browser_cache_ttl_set`, `pages_deploy_retry` |
| high | `dns_delete` (preview), `purge_cache_all`, `firewall_rule_add` (preview), `firewall_rule_set` (preview) |

Not done on purpose: deleting zones or accounts, billing, API token / member management, uploading Workers scripts.

Notes on the design:

- A zone is addressed by its **domain name**; every zone action first looks the name up (`GET /zones?name=`) and stops with a clear error when it is not found or the token cannot see it.
- `default_account` (an account **name**, optional) narrows zone lists and chooses the account for account-level actions (Workers, Pages, R2, tunnels) when the token reaches several accounts. Without it the account of the first zone the token can see is used. The account id is taken from the zone (`account.id`), not from `/accounts`, because a token without "Account Settings: Read" gets an empty `/accounts` list (verified). So an account with no zone visible to the token cannot be used by those actions.
- `settings_set` accepts only: `ssl`, `always_use_https`, `min_tls_version`, `tls_1_3`, `development_mode`, `automatic_https_rewrites`, `security_level`, `cache_level`. The browser cache TTL is a number, so it has its own action `browser_cache_ttl_set`.
- WAF custom rules are split in two actions (`firewall_rule_add`, `firewall_rule_set` = change an existing rule by id) because a manifest cannot choose between POST and PATCH at run time. The zone must already have a custom rules ruleset (create the first rule in the dashboard); otherwise Cloudflare answers 404 and the user sees it.
- `analytics` takes `days` (1 to 31, default 7): the daily groups (`httpRequests1dGroups`) from `today - days` to `today` (UTC). "Last 24 hours" is approximated by `days: 1` (yesterday + today). Free plans limit how far back GraphQL can read.
- Lists are paginated (`per_page` 50 to 100, a few pages) and each result keeps only the useful fields.

## Tests

`tests/*.yaml` run every action against a fake Cloudflare (`go test ./internal/plugin/builtin`): success paths, zone not found, 401/403/429, pagination, request method/path/query/body, the `Authorization` header being injected, previews showing the real object, risk levels, profile names in the approval text, and that the fake token never appears in a result or an error.

## Verified against the real service?

Partly. Two real tokens were used **for GET requests only** (nothing was written, no POST/PUT/PATCH/DELETE was sent): a read-only analytics/logs token and a token with DNS permissions. Shapes and field names were compared; no real identifier or content is kept in this repository (all fixtures are fake).

Checked against real answers (GET):

- `verify_token` / healthcheck: `GET /user/tokens/verify` -> `result.status` is `active`; `expires_on` / `not_before` are absent when the token has none (the plugin leaves missing fields out).
- `accounts`: `GET /accounts` works, but answers an **empty list** (HTTP 200) for a token without "Account Settings: Read"; the `name` filter is accepted. Account-level actions therefore take the account id from the zone (see above).
- `zones`, `zone_get`: `GET /zones` fields (`id name status paused type name_servers plan.name account.id account.name activated_on modified_on ...`), filters `name`, `account.name`, `status`, `per_page` 50, `page`, and `result_info.total_pages`; an unknown name gives an empty list.
- `settings_get`: `GET /zones/{id}/settings` is a list of `{id, value, editable, modified_on}` (56 entries), `GET .../settings/{name}` a single object; `browser_cache_ttl` has an **integer** value; `modified_on` may be null.
- `dns_list`, `dns_get`: `GET /zones/{id}/dns_records` fields (`id type name content ttl proxied comment ...`), `per_page` 100, filters `type` and `content`, `result_info.total_pages`.
- `analytics`: a GraphQL **query** (read-only) for `httpRequests1dGroups` with `date_geq` / `date_leq` and the sum fields `requests cachedRequests bytes cachedBytes threats pageViews responseStatusMap{edgeResponseStatus requests}` returned data in the expected shape (`data.viewer.zones[0].httpRequests1dGroups[]`, `errors: null`); only the zone-level dataset was tried.
- `workers_list`: the path answers 200 (`result: []` for an account without scripts), so the path and permission name are right; the item fields are not verified. `tunnels`: the path and `is_deleted=false` answer 200 with `result_info` (an account without tunnels), item fields not verified.
- `workers_logs`: `POST /accounts/{id}/workers/observability/telemetry/query` with `view: events`, `dry: true` (the query is not saved), `timeframe.from/to` as **numbers** (epoch milliseconds, built with `{{now|add_hours(-params.hours ?? 1)|epoch_ms}}`; ISO strings are refused with 400) and `parameters.datasets: [cloudflare-workers]` answered 200 with `result.events.{events,count,series}`. The account tested had no events, so the **fields of an event are not verified** (the action returns each event as it is, cut by `limit`). Filters (`parameters.filters`) were not tried and are not offered. An earlier probe without `dry` returned a stored-query object (`query.id`, `created`), so keep `dry: true`.
- Errors: a 403 answer has `errors[0].message` (what the plugin shows).

**Not verified with a real token** (the tokens have no permission, or the call would write, or it needs a POST):

- `firewall_rules`, `pages_projects`, `pages_deployments`, `r2_buckets`: the test tokens have no permission (403), so only the paths and the 403 shape are known, **not the success answers**; the item fields of `workers_list` and `tunnels` are unverified too (the accounts tested have none); the field mappings are from knowledge of the API (Pages `latest_deployment.latest_stage.status`, `deployment_trigger.metadata.*`; R2 `result.buckets[]`; tunnels `is_deleted=false`, `tun_type`). The Pages list is not paginated here.
- `analytics` at account level, and the Workers Observability / log endpoints: not used by this plugin, not tried.
- Every writing action (`dns_create`, `dns_update`, `dns_delete`, `purge_cache_urls`, `purge_cache_all`, `settings_set`, `browser_cache_ttl_set`, `pages_deploy_retry`, `firewall_rule_add`, `firewall_rule_set`): **not verified with a real token for writes**; they are tested against the fake service only. Unverified details: `ttl: 1` = automatic, partial `PATCH` bodies for DNS records, whether the WAF add/change answers return the whole ruleset (`result.rules`) or just the rule, `purge_cache` `tags`/`hosts` availability per plan, and which values each zone setting accepts.
- The permission names in the token table (Zone WAF, Cloudflare Pages, Workers R2 Storage, Cloudflare Tunnel, Analytics, Cache Purge) are from memory of the dashboard; check them when creating a token.
- An account-owned token (Account API Tokens) cannot use `/user/tokens/verify`; "Test connection" would call it invalid.
- `logs_received` (zone logs, `GET /zones/{id}/logs/received`) was **not added**: it answered 403 `auth.forbidden` with the test token (it needs Logs Read and normally an Enterprise plan), and it returns newline-delimited JSON, which the engine cannot map. Its field list endpoint (`/logs/received/fields`) works.
