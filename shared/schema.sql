-- ServerMaster local database, schema version 1. SQLite. Both clients apply this file verbatim on first run.
-- Credentials are never stored here: secret_ref points into the OS keychain.
PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
INSERT OR IGNORE INTO meta (key, value) VALUES ('schema_version', '1');

CREATE TABLE IF NOT EXISTS server_group (
  id    INTEGER PRIMARY KEY,
  name  TEXT NOT NULL UNIQUE,
  sort  INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS server (
  id             TEXT PRIMARY KEY,                 -- stable uuid
  alias          TEXT NOT NULL UNIQUE,             -- what the user and the assistant call it
  group_id       INTEGER REFERENCES server_group(id) ON DELETE SET NULL,
  tags           TEXT NOT NULL DEFAULT '[]',       -- JSON array
  os_family      TEXT NOT NULL DEFAULT 'linux',    -- linux | windows
  host           TEXT NOT NULL,
  port           INTEGER NOT NULL DEFAULT 22,
  username       TEXT NOT NULL,
  auth_type      TEXT NOT NULL,                    -- password | key | agent
  key_path       TEXT,                             -- for auth_type = key, when the key lives on disk
  secret_ref     TEXT,                             -- keychain entry: password or key passphrase
  jump_server_id TEXT REFERENCES server(id) ON DELETE SET NULL,
  proxy_id       TEXT,                             -- app proxy (setting net.proxy) the SSH connection goes through; exclusive with jump_server_id
  hostkey_fp     TEXT,                             -- SHA256:..., set on first trusted connection
  country        TEXT,                             -- ISO 3166 alpha-2, for the card
  city           TEXT,
  provider       TEXT,
  console_url    TEXT,
  renew_url      TEXT,
  note           TEXT NOT NULL DEFAULT '',
  sort           INTEGER NOT NULL DEFAULT 0,
  created_at     INTEGER NOT NULL                  -- unix seconds
);

CREATE TABLE IF NOT EXISTS sysinfo (
  server_id   TEXT PRIMARY KEY REFERENCES server(id) ON DELETE CASCADE,
  json        TEXT NOT NULL,                       -- last `sysinfo` script result
  updated_at  INTEGER NOT NULL
);

-- Raw samples kept 24h; rolled up into metric_5m and metric_1h.
CREATE TABLE IF NOT EXISTS metric_sample (
  server_id  TEXT NOT NULL REFERENCES server(id) ON DELETE CASCADE,
  ts         INTEGER NOT NULL,
  cpu        REAL,          -- percent 0-100, computed from two collects
  mem_used   INTEGER,
  mem_total  INTEGER,
  disk_used  INTEGER,       -- sum over disks
  disk_total INTEGER,
  load1      REAL,
  net_rx_bps REAL,
  net_tx_bps REAL,
  PRIMARY KEY (server_id, ts)
) WITHOUT ROWID;
-- Rollups: bucket 300 (kept 30 days) and 3600 (kept 1 year).
CREATE TABLE IF NOT EXISTS metric_rollup (
  server_id  TEXT NOT NULL REFERENCES server(id) ON DELETE CASCADE,
  bucket     INTEGER NOT NULL,   -- 300 or 3600
  ts         INTEGER NOT NULL,   -- bucket start
  cpu_avg REAL, cpu_max REAL, mem_used_avg INTEGER, net_rx_bps_avg REAL, net_tx_bps_avg REAL,
  PRIMARY KEY (server_id, bucket, ts)
) WITHOUT ROWID;

-- Monthly traffic accounting without an agent: counters are accumulated between samples.
CREATE TABLE IF NOT EXISTS traffic_counter (
  server_id  TEXT NOT NULL REFERENCES server(id) ON DELETE CASCADE,
  iface      TEXT NOT NULL,
  boot_id    TEXT NOT NULL,
  last_rx    INTEGER NOT NULL,
  last_tx    INTEGER NOT NULL,
  ts         INTEGER NOT NULL,
  PRIMARY KEY (server_id, iface)
);
CREATE TABLE IF NOT EXISTS traffic_month (
  server_id     TEXT NOT NULL REFERENCES server(id) ON DELETE CASCADE,
  period_start  TEXT NOT NULL,       -- YYYY-MM-DD, the billing day that opened the period
  rx_bytes      INTEGER NOT NULL DEFAULT 0,
  tx_bytes      INTEGER NOT NULL DEFAULT 0,
  source        TEXT NOT NULL,       -- vnstat | counters | manual
  calibrated_at INTEGER,
  PRIMARY KEY (server_id, period_start)
);

CREATE TABLE IF NOT EXISTS billing (
  server_id     TEXT PRIMARY KEY REFERENCES server(id) ON DELETE CASCADE,
  price         REAL NOT NULL,
  currency      TEXT NOT NULL,       -- ISO 4217
  cycle_months  INTEGER NOT NULL,    -- 1, 3, 6, 12; 0 = one-off
  next_due      TEXT NOT NULL,       -- YYYY-MM-DD
  auto_renew    INTEGER NOT NULL DEFAULT 0,
  remind_days   TEXT NOT NULL DEFAULT '[7,3,1]',
  traffic_quota INTEGER,             -- bytes per period, NULL = unlimited
  traffic_mode  TEXT NOT NULL DEFAULT 'both',  -- both | out | max
  billing_day   INTEGER NOT NULL DEFAULT 1
);

CREATE TABLE IF NOT EXISTS template (
  id          TEXT PRIMARY KEY,
  name        TEXT NOT NULL,
  grp         TEXT NOT NULL DEFAULT '',
  risk        TEXT NOT NULL,          -- low | medium | high
  params      TEXT NOT NULL DEFAULT '[]',
  scripts     TEXT NOT NULL,          -- JSON {family: script}
  builtin     INTEGER NOT NULL DEFAULT 0,
  updated_at  INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS job (
  id          TEXT PRIMARY KEY,
  kind        TEXT NOT NULL,          -- template | command | test
  title       TEXT NOT NULL,
  template_id TEXT,
  command     TEXT,
  params      TEXT NOT NULL DEFAULT '{}',
  source      TEXT NOT NULL,          -- user | assistant
  created_at  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS job_run (
  id          INTEGER PRIMARY KEY,
  job_id      TEXT NOT NULL REFERENCES job(id) ON DELETE CASCADE,
  server_id   TEXT NOT NULL REFERENCES server(id) ON DELETE CASCADE,
  status      TEXT NOT NULL,          -- queued | running | ok | failed | skipped | cancelled
  exit_code   INTEGER,
  started_at  INTEGER,
  ended_at    INTEGER,
  output      TEXT NOT NULL DEFAULT '',  -- truncated head + tail; full output in output_path
  output_path TEXT
);

CREATE TABLE IF NOT EXISTS test_result (
  id         INTEGER PRIMARY KEY,
  server_id  TEXT NOT NULL REFERENCES server(id) ON DELETE CASCADE,
  kind       TEXT NOT NULL,           -- latency | speed | route | bench
  ts         INTEGER NOT NULL,
  json       TEXT NOT NULL
);

-- Reply time and loss from a server to the three carriers, one row per carrier per monitor sample (the host cards'
-- three-carrier strips): the pings sent, how many were answered, the mean reply time. Kept 3 days.
CREATE TABLE IF NOT EXISTS carrier_sample (
  server_id  TEXT NOT NULL REFERENCES server(id) ON DELETE CASCADE,
  carrier    TEXT NOT NULL,           -- ct | cu | cm
  ts         INTEGER NOT NULL,
  target     TEXT NOT NULL,           -- the route target's name, e.g. 上海电信
  sent       INTEGER NOT NULL,
  recv       INTEGER NOT NULL,
  avg_ms     REAL NOT NULL,           -- 0 when nothing came back
  PRIMARY KEY (server_id, carrier, ts)
);

-- Reply time and loss from this machine to a server's SSH port, one row per monitor sample (the host cards' 本机 strips):
-- a few TCP connects, how many were sent and answered, and the mean connect time. Kept 3 days.
CREATE TABLE IF NOT EXISTS latency_sample (
  server_id  TEXT NOT NULL REFERENCES server(id) ON DELETE CASCADE,
  ts         INTEGER NOT NULL,
  sent       INTEGER NOT NULL,
  recv       INTEGER NOT NULL,
  avg_ms     REAL NOT NULL,           -- 0 when nothing came back
  PRIMARY KEY (server_id, ts)
);

CREATE TABLE IF NOT EXISTS llm_provider (
  id          TEXT PRIMARY KEY,
  kind        TEXT NOT NULL,          -- openai | anthropic
  name        TEXT NOT NULL,
  base_url    TEXT NOT NULL,
  model       TEXT NOT NULL,
  secret_ref  TEXT,
  trusted     INTEGER NOT NULL DEFAULT 0,  -- 1 = skip L1/L2 redaction (local models)
  sort        INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS chat_session (
  id         TEXT PRIMARY KEY,
  scope      TEXT,                    -- server id, or NULL for all servers
  provider_id TEXT REFERENCES llm_provider(id) ON DELETE SET NULL,
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS chat_message (
  id          INTEGER PRIMARY KEY,
  session_id  TEXT NOT NULL REFERENCES chat_session(id) ON DELETE CASCADE,
  role        TEXT NOT NULL,          -- user | assistant | tool
  content     TEXT NOT NULL,          -- as sent to the model (redacted)
  tool_json   TEXT,
  ts          INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS redact_map (
  session_id  TEXT NOT NULL REFERENCES chat_session(id) ON DELETE CASCADE,
  placeholder TEXT NOT NULL,
  kind        TEXT NOT NULL,
  value_enc   BLOB NOT NULL,          -- encrypted with a key held in the OS keychain
  PRIMARY KEY (session_id, placeholder)
);

CREATE TABLE IF NOT EXISTS setting (key TEXT PRIMARY KEY, value TEXT NOT NULL);

-- The assistant conversations as the user saw them (real values, local only), one row per conversation.
CREATE TABLE IF NOT EXISTS ai_chat (
  id          TEXT PRIMARY KEY,
  scope_key   TEXT NOT NULL,           -- "all", or the sorted server ids of a single/selection scope
  scope_kind  INTEGER NOT NULL,        -- 0 all, 1 one server, 2 selection
  scope_label TEXT NOT NULL,           -- "全部服务器", "仅 fra-db-01", "选中 3 台"
  hosts       TEXT NOT NULL DEFAULT '', -- aliases, for search
  title       TEXT NOT NULL,
  search      TEXT NOT NULL DEFAULT '', -- plain text of the conversation, for search
  body        TEXT NOT NULL,           -- JSON of the messages
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS ai_chat_scope ON ai_chat(scope_key, updated_at);
-- Pictures of a conversation (sent by the user or by the model), already made smaller (spec/design/ai-images.md);
-- the body names them by id. They go with the conversation.
CREATE TABLE IF NOT EXISTS ai_chat_image (
  chat_id     TEXT NOT NULL REFERENCES ai_chat(id) ON DELETE CASCADE,
  id          TEXT NOT NULL,           -- hash of the stored bytes
  mime        TEXT NOT NULL,
  data        BLOB NOT NULL,
  PRIMARY KEY (chat_id, id)
);

-- Host monitoring service (spec/design/host-agent.md): the app's cache of what the hosts recorded. All rows are
-- replaceable copies: the host keeps the originals, the cache is rebuilt when the data format or the install changes.
CREATE TABLE IF NOT EXISTS agent_traffic (
  server_id TEXT NOT NULL REFERENCES server(id) ON DELETE CASCADE,
  hour      INTEGER NOT NULL,          -- start of the hour, UTC seconds (multiple of 3600)
  iface     TEXT NOT NULL,
  rx        INTEGER NOT NULL,
  tx        INTEGER NOT NULL,
  PRIMARY KEY (server_id, hour, iface)
);
CREATE TABLE IF NOT EXISTS agent_sys (    -- 5-minute samples, kept 14 days
  server_id TEXT NOT NULL REFERENCES server(id) ON DELETE CASCADE,
  ts        INTEGER NOT NULL,
  cpu       REAL NOT NULL,
  load1     REAL NOT NULL,
  mem       REAL NOT NULL,
  disk      REAL NOT NULL,
  PRIMARY KEY (server_id, ts)
);
CREATE TABLE IF NOT EXISTS agent_sys_hour ( -- hourly figures derived from agent_sys, kept 400 days
  server_id TEXT NOT NULL REFERENCES server(id) ON DELETE CASCADE,
  hour      INTEGER NOT NULL,
  cpu_avg   REAL NOT NULL,
  cpu_max   REAL NOT NULL,
  load_avg  REAL NOT NULL,
  mem_avg   REAL NOT NULL,
  disk      REAL NOT NULL,
  PRIMARY KEY (server_id, hour)
);
CREATE TABLE IF NOT EXISTS agent_event (  -- parsed events, newest 20000 per host, kept 400 days
  server_id TEXT NOT NULL REFERENCES server(id) ON DELETE CASCADE,
  ts        INTEGER NOT NULL,
  kind      TEXT NOT NULL,
  target    TEXT NOT NULL,
  level     TEXT NOT NULL,             -- info | warn | critical
  summary   TEXT NOT NULL,
  detail    TEXT NOT NULL,             -- JSON
  PRIMARY KEY (server_id, ts, kind, target)
);
CREATE INDEX IF NOT EXISTS agent_event_ts ON agent_event(server_id, ts);
CREATE TABLE IF NOT EXISTS agent_rollup ( -- per UTC day, recomputed for the days new data touches
  server_id     TEXT NOT NULL REFERENCES server(id) ON DELETE CASCADE,
  day           TEXT NOT NULL,         -- YYYY-MM-DD (UTC)
  online_sec    INTEGER NOT NULL DEFAULT 0,
  outage_count  INTEGER NOT NULL DEFAULT 0,
  outage_sec    INTEGER NOT NULL DEFAULT 0,
  route_changes INTEGER NOT NULL DEFAULT 0,
  alerts        INTEGER NOT NULL DEFAULT 0,
  boots         INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (server_id, day)
);
CREATE TABLE IF NOT EXISTS agent_state (
  server_id     TEXT PRIMARY KEY REFERENCES server(id) ON DELETE CASCADE,
  installed     INTEGER NOT NULL DEFAULT 0,
  version       INTEGER NOT NULL DEFAULT 0,
  fmt           INTEGER NOT NULL DEFAULT 0,
  scheduler     TEXT NOT NULL DEFAULT '',
  install_id    TEXT NOT NULL DEFAULT '',
  installed_at  INTEGER NOT NULL DEFAULT 0,
  last_sample   INTEGER NOT NULL DEFAULT 0,
  last_sync     INTEGER NOT NULL DEFAULT 0,
  cursor_traffic INTEGER NOT NULL DEFAULT 0,
  cursor_sys    INTEGER NOT NULL DEFAULT 0,
  cursor_event  INTEGER NOT NULL DEFAULT 0,
  conf_hash     TEXT NOT NULL DEFAULT '',  -- hash of the configuration the host was last given
  last_ok       INTEGER NOT NULL DEFAULT 0,
  err           TEXT NOT NULL DEFAULT '',
  base_period   TEXT NOT NULL DEFAULT '',  -- traffic accounting: the period of the install, and what the app had counted before
  base_rx       INTEGER NOT NULL DEFAULT 0,
  base_tx       INTEGER NOT NULL DEFAULT 0
);
