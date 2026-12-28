#!/usr/bin/env bash
# 萬星词元 (sub2api fork) — FACET 本地部署 recipe (v0.2)
#
# 目标：在一台已经装有 PostgreSQL / Redis / Go 的本机，用原生进程把词元跑起来，
# 并生成 FACET 第七层「词元」可用的只读 admin key。它不依赖 Docker，也不另起
# PostgreSQL 实例：数据库按本机共享 PG 的 role+database 逻辑隔离。
#
# 用法：
#   deploy/facet-local.sh up [--build]   # 首次会创建 role/db、Redis、构建并启动、生成只读 key
#   deploy/facet-local.sh install-service    # 安装 launchd 登录自启（RunAtLoad + 崩溃拉起）
#   deploy/facet-local.sh uninstall-service  # 卸载 launchd 服务（保留数据与 Redis 状态）
#   deploy/facet-local.sh status         # 探活 + 输出接入 FACET 所需的环境变量
#   deploy/facet-local.sh logs [-f]      # 查看 server 日志
#   deploy/facet-local.sh down           # 停止本 recipe 启动的 server 与 Redis（保留数据）
#   deploy/facet-local.sh facet-env      # 打印可 source 的 FACET 接入环境变量
#   deploy/facet-local.sh mcp-json       # 打印 FACET operator mcp.json 的只读 MCP 桥接条目
#
# 状态目录默认 ~/.facet/ciyuan-local（可用 CIYUAN_LOCAL_STATE_DIR 覆盖，权限 700）。
# 端口默认 32080 / Redis 6390，可用 CIYUAN_LOCAL_PORT / CIYUAN_LOCAL_REDIS_PORT 覆盖。

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
STATE_DIR="${CIYUAN_LOCAL_STATE_DIR:-$HOME/.facet/ciyuan-local}"
ENV_FILE="$STATE_DIR/.env"
DATA_DIR="$STATE_DIR/data"
RUN_DIR="$STATE_DIR/run"
LOG_DIR="$STATE_DIR/logs"
REDIS_DIR="$STATE_DIR/redis"
BIN="${CIYUAN_LOCAL_BIN:-$STATE_DIR/bin/sub2api}"
SERVICE_LABEL="cloud.finddata.ciyuan-local"
SERVICE_PLIST="$HOME/Library/LaunchAgents/$SERVICE_LABEL.plist"

PORT="${CIYUAN_LOCAL_PORT:-32080}"
REDIS_PORT="${CIYUAN_LOCAL_REDIS_PORT:-6390}"
BASE_URL="http://127.0.0.1:$PORT"

DB_HOST="${CIYUAN_LOCAL_DB_HOST:-127.0.0.1}"
DB_PORT="${CIYUAN_LOCAL_DB_PORT:-5432}"
DB_USER="${CIYUAN_LOCAL_DB_USER:-ciyuan}"
DB_NAME="${CIYUAN_LOCAL_DB_NAME:-ciyuan_local}"
DB_ADMIN_USER="${CIYUAN_LOCAL_DB_ADMIN_USER:-$(id -un)}"

PSQL="${PSQL:-}"
if [ -z "$PSQL" ]; then
  if command -v psql >/dev/null 2>&1; then
    PSQL="$(command -v psql)"
  elif [ -x /opt/homebrew/opt/postgresql@17/bin/psql ]; then
    PSQL="/opt/homebrew/opt/postgresql@17/bin/psql"
  elif [ -x /opt/homebrew/bin/psql ]; then
    PSQL="/opt/homebrew/bin/psql"
  else
    echo "facet-local: psql not found; install PostgreSQL or set PSQL=/path/to/psql" >&2
    exit 1
  fi
fi

log() { printf '[ciyuan-local] %s\n' "$*"; }
die() { printf '[ciyuan-local] ERROR: %s\n' "$*" >&2; exit 1; }

rand_hex() {
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex "${1:-24}"
  else
    node -e "console.log(require('crypto').randomBytes(${1:-24}).toString('hex'))"
  fi
}

load_env() {
  if [ -f "$ENV_FILE" ]; then
    set -a
    # shellcheck disable=SC1090
    . "$ENV_FILE"
    set +a
  fi
}

ensure_state_dirs() {
  mkdir -p "$STATE_DIR" "$DATA_DIR" "$RUN_DIR" "$LOG_DIR" "$REDIS_DIR" "$(dirname "$BIN")"
  chmod 700 "$STATE_DIR" "$RUN_DIR"
}

write_env_file() {
  # 只在首次 up 时写基础凭据；后续不会悄悄轮换密码。
  umask 077
  cat >"$ENV_FILE" <<EOF
# 萬星词元 · FACET 本地部署状态（自动生成；权限 600）
CIYUAN_LOCAL_DB_PASSWORD=$CIYUAN_LOCAL_DB_PASSWORD
CIYUAN_LOCAL_REDIS_PASSWORD=$CIYUAN_LOCAL_REDIS_PASSWORD
CIYUAN_LOCAL_ADMIN_EMAIL=$CIYUAN_LOCAL_ADMIN_EMAIL
CIYUAN_LOCAL_ADMIN_PASSWORD=$CIYUAN_LOCAL_ADMIN_PASSWORD
CIYUAN_LOCAL_JWT_SECRET=$CIYUAN_LOCAL_JWT_SECRET
EOF
  if [ -n "${SUB2API_ADMIN_KEY:-}" ]; then
    printf 'SUB2API_ADMIN_KEY=%s\n' "$SUB2API_ADMIN_KEY" >>"$ENV_FILE"
  fi
  chmod 600 "$ENV_FILE"
}

init_env() {
  ensure_state_dirs
  if [ -f "$ENV_FILE" ]; then
    load_env
    return
  fi
  export CIYUAN_LOCAL_DB_PASSWORD="${CIYUAN_LOCAL_DB_PASSWORD:-$(rand_hex 24)}"
  export CIYUAN_LOCAL_REDIS_PASSWORD="${CIYUAN_LOCAL_REDIS_PASSWORD:-$(rand_hex 24)}"
  export CIYUAN_LOCAL_ADMIN_EMAIL="${CIYUAN_LOCAL_ADMIN_EMAIL:-admin@ciyuan.local}"
  export CIYUAN_LOCAL_ADMIN_PASSWORD="${CIYUAN_LOCAL_ADMIN_PASSWORD:-$(rand_hex 16)}"
  export CIYUAN_LOCAL_JWT_SECRET="${CIYUAN_LOCAL_JWT_SECRET:-$(rand_hex 32)}"
  export SUB2API_ADMIN_KEY="${SUB2API_ADMIN_KEY:-}"
  write_env_file
}

save_env_key() {
  local name="$1" value="$2"
  python3 - "$ENV_FILE" "$name" "$value" <<'PY'
import sys
path, name, value = sys.argv[1:4]
lines = []
found = False
try:
    with open(path, "r", encoding="utf-8") as f:
        for line in f.read().splitlines():
            if line.startswith(name + "="):
                lines.append(f"{name}={value}")
                found = True
            else:
                lines.append(line)
except FileNotFoundError:
    pass
if not found:
    lines.append(f"{name}={value}")
with open(path, "w", encoding="utf-8") as f:
    f.write("\n".join(lines) + "\n")
PY
  chmod 600 "$ENV_FILE"
}

psql_admin() {
  "$PSQL" -h "$DB_HOST" -p "$DB_PORT" -U "$DB_ADMIN_USER" -d postgres -v ON_ERROR_STOP=1 "$@"
}

ensure_postgres() {
  if ! psql_admin -tAc "SELECT 1" >/dev/null 2>&1; then
    die "cannot connect to shared PostgreSQL at $DB_HOST:$DB_PORT as $DB_ADMIN_USER (recipe reuses the single local PostgreSQL instance)"
  fi
  local role_exists db_exists
  role_exists="$(psql_admin -tAc "SELECT 1 FROM pg_roles WHERE rolname='$DB_USER'")"
  if [ "$role_exists" != "1" ]; then
    psql_admin -c "CREATE ROLE $DB_USER LOGIN PASSWORD '$CIYUAN_LOCAL_DB_PASSWORD'" >/dev/null
    log "created PostgreSQL role $DB_USER"
  else
    # 保持 role 密码与本地状态文件一致（只影响本 recipe 的逻辑 role）。
    psql_admin -c "ALTER ROLE $DB_USER WITH LOGIN PASSWORD '$CIYUAN_LOCAL_DB_PASSWORD'" >/dev/null
  fi
  db_exists="$(psql_admin -tAc "SELECT 1 FROM pg_database WHERE datname='$DB_NAME'")"
  if [ "$db_exists" != "1" ]; then
    psql_admin -c "CREATE DATABASE $DB_NAME OWNER $DB_USER" >/dev/null
    log "created PostgreSQL database $DB_NAME (owner $DB_USER)"
  fi
}

redis_ping() {
  REDISCLI_AUTH="${CIYUAN_LOCAL_REDIS_PASSWORD:-}" redis-cli -h 127.0.0.1 -p "$REDIS_PORT" ping 2>/dev/null | grep -q PONG
}

ensure_redis() {
  if redis_ping; then
    log "Redis already running on 127.0.0.1:$REDIS_PORT"
    return
  fi
  if command -v lsof >/dev/null 2>&1 && lsof -nP -iTCP:"$REDIS_PORT" -sTCP:LISTEN >/dev/null 2>&1; then
    die "port $REDIS_PORT is already in use by another process (refusing to reuse it)"
  fi
  command -v redis-server >/dev/null 2>&1 || die "redis-server not found in PATH"
  redis-server \
    --bind 127.0.0.1 --port "$REDIS_PORT" \
    --requirepass "$CIYUAN_LOCAL_REDIS_PASSWORD" \
    --dir "$REDIS_DIR" --dbfilename dump.rdb --save "" \
    --daemonize yes --pidfile "$RUN_DIR/redis.pid" --logfile "$LOG_DIR/redis.log"
  for _ in $(seq 1 20); do
    if redis_ping; then
      log "started Redis on 127.0.0.1:$REDIS_PORT"
      return
    fi
    sleep 0.25
  done
  die "Redis did not become ready on 127.0.0.1:$REDIS_PORT (see $LOG_DIR/redis.log)"
}

build_binary() {
  local force="${1:-}"
  if [ "$force" != "--build" ] && [ "$force" != "1" ] && [ -x "$BIN" ]; then
    return
  fi
  command -v go >/dev/null 2>&1 || die "go not found in PATH (needed to build sub2api)"
  log "building sub2api -> $BIN"
  (cd "$ROOT/backend" && go build -o "$BIN" ./cmd/server)
}

server_pid_alive() {
  local pid_file="$RUN_DIR/server.pid"
  [ -f "$pid_file" ] || return 1
  local pid
  pid="$(cat "$pid_file" 2>/dev/null || true)"
  [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null
}

health_ok() {
  curl -fsS -m 2 "$BASE_URL/health" >/dev/null 2>&1
}

wait_health() {
  for _ in $(seq 1 90); do
    if health_ok; then return 0; fi
    if ! server_pid_alive && ! service_loaded; then
      tail -40 "$LOG_DIR/server.log" >&2 || true
      die "sub2api exited during startup (see $LOG_DIR/server.log)"
    fi
    sleep 1
  done
  tail -40 "$LOG_DIR/server.log" >&2 || true
  die "sub2api did not become healthy at $BASE_URL/health within 90s"
}

service_supported() { [ "$(uname -s)" = "Darwin" ] && command -v launchctl >/dev/null 2>&1; }

service_loaded() {
  service_supported || return 1
  launchctl print "gui/$(id -u)/$SERVICE_LABEL" >/dev/null 2>&1
}

# Foreground entry used by both launchd and the nohup fallback. Writes its own
# PID (after exec the PID is the sub2api server) so status/down stay identical
# across launchd and manual launches.
cmd_serve() {
  init_env
  ensure_state_dirs
  ensure_postgres
  ensure_redis
  log "serving sub2api at $BASE_URL (DATA_DIR=$DATA_DIR)"
  echo $$ >"$RUN_DIR/server.pid"
  cd "$DATA_DIR"
  exec env \
    DATA_DIR="$DATA_DIR" \
    AUTO_SETUP=true \
    DATABASE_HOST="$DB_HOST" \
    DATABASE_PORT="$DB_PORT" \
    DATABASE_USER="$DB_USER" \
    DATABASE_PASSWORD="$CIYUAN_LOCAL_DB_PASSWORD" \
    DATABASE_DBNAME="$DB_NAME" \
    DATABASE_SSLMODE=disable \
    REDIS_HOST=127.0.0.1 \
    REDIS_PORT="$REDIS_PORT" \
    REDIS_PASSWORD="$CIYUAN_LOCAL_REDIS_PASSWORD" \
    REDIS_DB=0 \
    ADMIN_EMAIL="$CIYUAN_LOCAL_ADMIN_EMAIL" \
    ADMIN_PASSWORD="$CIYUAN_LOCAL_ADMIN_PASSWORD" \
    JWT_SECRET="$CIYUAN_LOCAL_JWT_SECRET" \
    JWT_EXPIRE_HOUR=24 \
    SERVER_HOST=127.0.0.1 \
    SERVER_PORT="$PORT" \
    SERVER_MODE=release \
    TZ=Asia/Shanghai \
    SUB2API_NO_SUPERVISOR=1 \
    "$BIN"
}

start_server() {
  if server_pid_alive && health_ok; then
    log "sub2api already running at $BASE_URL (pid $(cat "$RUN_DIR/server.pid"))"
    return
  fi
  if health_ok; then
    die "$BASE_URL/health is already answering but $RUN_DIR/server.pid is not ours; stop the other process first"
  fi
  log "starting sub2api at $BASE_URL (DATA_DIR=$DATA_DIR)"
  nohup "$BASH_SOURCE" _serve >>"$LOG_DIR/server.log" 2>&1 &
  wait_health
  log "sub2api is healthy at $BASE_URL"
}

mint_readonly_admin_key() {
  if [ -n "${SUB2API_ADMIN_KEY:-}" ]; then
    return
  fi
  command -v python3 >/dev/null 2>&1 || die "python3 is required to mint the scoped read-only admin key"
  log "minting FACET read-only admin key (dashboard.read/groups.read/ops.read + scoped accounts.read)"
  local login_body login_json access_token create_body create_json key
  login_body="$(python3 - "$CIYUAN_LOCAL_ADMIN_EMAIL" "$CIYUAN_LOCAL_ADMIN_PASSWORD" <<'PY'
import json, sys
print(json.dumps({"email": sys.argv[1], "password": sys.argv[2]}))
PY
)"
  login_json="$(curl -fsS -m 15 -H 'Content-Type: application/json' -d "$login_body" "$BASE_URL/api/v1/auth/login")" || die "admin login failed (check $LOG_DIR/server.log)"
  access_token="$(printf '%s' "$login_json" | python3 -c 'import sys,json; d=json.load(sys.stdin); print((d.get("data") or {}).get("access_token",""))')"
  [ -n "$access_token" ] || die "admin login returned no access_token: $login_json"
  # 新管理员首次访问 /api/v1/admin/* 前必须先确认部署合规承诺（AdminComplianceGuard 默认 423）。
  local compliance_json
  compliance_json="$(curl -fsS -m 15 -H 'Content-Type: application/json' -H "Authorization: Bearer $access_token" \
    -d '{"language":"zh","phrase":"我已阅读、理解并同意 Sub2API 部署与运营合规承诺"}' \
    "$BASE_URL/api/v1/admin/compliance/accept")" || die "admin compliance acknowledgement failed"
  # 只申请 FACET 第七层读取所需的只读权限：三个全站只读权限 + 覆盖全部分组/未分组、
  # 全部账户类型的 accounts.read 资源规则；不申请 full_access，也不含任何写权限。
  local create_body='{"name":"facet-local-readonly","description":"FACET ciyuan layer v0.1 read-only observability","enabled":true,"expires_at":null,"allowed_ips":[],"policy":{"full_access":false,"rules":[{"permissions":["accounts.read"],"group_ids":[],"all_groups":true,"include_ungrouped":true,"account_types":["oauth","setup-token","apikey","upstream","bedrock","service_account"],"platforms":[]}],"global_permissions":["dashboard.read","groups.read","ops.read"]}}'
  create_json="$(curl -fsS -m 15 -H 'Content-Type: application/json' -H "Authorization: Bearer $access_token" -d "$create_body" "$BASE_URL/api/v1/admin/settings/admin-api-keys")" || die "creating scoped admin key failed"
  key="$(printf '%s' "$create_json" | python3 -c 'import sys,json; d=json.load(sys.stdin); print((d.get("data") or {}).get("key",""))')"
  [ -n "$key" ] || die "scoped admin key response carried no key: $create_json"
  SUB2API_ADMIN_KEY="$key"
  export SUB2API_ADMIN_KEY
  save_env_key SUB2API_ADMIN_KEY "$key"
  log "saved read-only admin key to $ENV_FILE"
}

print_facet_env() {
  printf 'export FACET_CIYUAN_URL=%s\n' "$BASE_URL"
  printf 'export FACET_CIYUAN_WORKBENCH_URL=%s\n' "$BASE_URL"
  printf 'export SUB2API_BASE_URL=%s\n' "$BASE_URL"
  if [ -n "${SUB2API_ADMIN_KEY:-}" ]; then
    printf 'export SUB2API_ADMIN_KEY=%s\n' "$SUB2API_ADMIN_KEY"
  fi
}

print_mcp_json() {
  # Stable operator mcp.json entry (no plaintext secret: envRefs pull the
  # read-only credential from the broker's own environment at patch-write time).
  cat <<'JSON'
{
  "mcpServers": {
    "ciyuan-admin": {
      "command": "node",
      "args": ["server/ciyuan-mcp.js"],
      "envRefs": ["SUB2API_BASE_URL", "SUB2API_ADMIN_KEY"],
      "envRefsOptional": ["FACET_CIYUAN_URL", "FACET_BROKER_URL"]
    }
  }
}
JSON
}

cmd_up() {
  local build_flag="${1:-}"
  init_env
  ensure_state_dirs
  ensure_postgres
  build_binary "$build_flag"
  if service_supported && [ -f "$SERVICE_PLIST" ]; then
    if service_loaded; then
      if [ "$build_flag" = "--build" ] || [ "$build_flag" = "1" ] || ! health_ok; then
        log "restarting launchd service $SERVICE_LABEL"
        launchctl kickstart -k "gui/$(id -u)/$SERVICE_LABEL"
      else
        log "launchd service already running ($SERVICE_LABEL)"
      fi
    else
      log "loading launchd service $SERVICE_LABEL"
      launchctl bootstrap "gui/$(id -u)" "$SERVICE_PLIST"
    fi
    wait_health
    log "sub2api is healthy at $BASE_URL (launchd $SERVICE_LABEL)"
  else
    ensure_redis
    start_server
  fi
  mint_readonly_admin_key
  log "ready. To wire FACET:"
  print_facet_env
}

cmd_status() {
  load_env || true
  ensure_state_dirs
  local redis_state="down" server_state="down"
  if redis_ping; then redis_state="ok"; fi
  if health_ok; then server_state="ok"; fi
  printf 'state_dir=%s\n' "$STATE_DIR"
  printf 'server=%s (%s) pid=%s\n' "$BASE_URL" "$server_state" "$(cat "$RUN_DIR/server.pid" 2>/dev/null || echo '-')"
  printf 'redis=127.0.0.1:%s (%s)\n' "$REDIS_PORT" "$redis_state"
  local service_state="absent"
  if [ -f "$SERVICE_PLIST" ]; then service_state="installed"; fi
  if service_loaded; then service_state="loaded"; fi
  printf 'service=%s (%s)\n' "$SERVICE_LABEL" "$service_state"
  printf 'postgres=%s:%s/%s (role %s)\n' "$DB_HOST" "$DB_PORT" "$DB_NAME" "$DB_USER"
  if [ "$server_state" = "ok" ]; then
    printf 'health='; curl -fsS -m 3 "$BASE_URL/health" || true; printf '\n'
  fi
  if [ -n "${SUB2API_ADMIN_KEY:-}" ]; then
    printf 'readonly_admin_key=configured\n'
  else
    printf 'readonly_admin_key=missing (run up first)\n'
  fi
}

cmd_down() {
  load_env || true
  if service_loaded; then
    launchctl bootout "gui/$(id -u)/$SERVICE_LABEL" 2>/dev/null || true
    log "unloaded launchd service $SERVICE_LABEL"
  fi
  if server_pid_alive; then
    local pid
    pid="$(cat "$RUN_DIR/server.pid")"
    kill "$pid" 2>/dev/null || true
    for _ in $(seq 1 20); do
      kill -0 "$pid" 2>/dev/null || break
      sleep 0.5
    done
    if kill -0 "$pid" 2>/dev/null; then kill -9 "$pid" 2>/dev/null || true; fi
    rm -f "$RUN_DIR/server.pid"
    log "stopped sub2api (pid $pid)"
  else
    rm -f "$RUN_DIR/server.pid"
    log "sub2api not running"
  fi
  if redis_ping; then
    REDISCLI_AUTH="${CIYUAN_LOCAL_REDIS_PASSWORD:-}" redis-cli -h 127.0.0.1 -p "$REDIS_PORT" shutdown nosave >/dev/null 2>&1 || true
    log "stopped Redis on 127.0.0.1:$REDIS_PORT"
  fi
}

write_service_plist() {
  mkdir -p "$HOME/Library/LaunchAgents"
  python3 - "$SERVICE_PLIST" "$ROOT/deploy/facet-local.sh" "$STATE_DIR" "$LOG_DIR" <<'PYGEN'
import os, plistlib, sys
plist_path, script_path, state_dir, log_dir = sys.argv[1:5]
doc = {
    "Label": "cloud.finddata.ciyuan-local",
    "ProgramArguments": ["/bin/bash", script_path, "_serve"],
    "RunAtLoad": True,
    "KeepAlive": {"SuccessfulExit": False},
    "ThrottleInterval": 5,
    "ProcessType": "Background",
    "EnvironmentVariables": {
        "PATH": "/opt/homebrew/bin:/opt/homebrew/opt/postgresql@17/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin",
        "HOME": os.environ.get("HOME", ""),
        "CIYUAN_LOCAL_STATE_DIR": state_dir,
    },
    "StandardOutPath": os.path.join(log_dir, "service.out.log"),
    "StandardErrorPath": os.path.join(log_dir, "service.err.log"),
}
with open(plist_path, "wb") as f:
    plistlib.dump(doc, f)
PYGEN
  chmod 644 "$SERVICE_PLIST"
}

cmd_install_service() {
  service_supported || die "install-service is only supported on macOS (launchd)"
  init_env
  ensure_state_dirs
  ensure_postgres
  build_binary
  if server_pid_alive && ! service_loaded; then
    local pid
    pid="$(cat "$RUN_DIR/server.pid" 2>/dev/null || true)"
    if [ -n "$pid" ]; then
      kill "$pid" 2>/dev/null || true
      for _ in $(seq 1 20); do
        kill -0 "$pid" 2>/dev/null || break
        sleep 0.5
      done
      if kill -0 "$pid" 2>/dev/null; then kill -9 "$pid" 2>/dev/null || true; fi
      log "stopped manually started sub2api (pid $pid) before installing launchd service"
    fi
    rm -f "$RUN_DIR/server.pid"
  fi
  write_service_plist
  if service_loaded; then
    launchctl bootout "gui/$(id -u)/$SERVICE_LABEL" 2>/dev/null || true
    sleep 1
  fi
  launchctl bootstrap "gui/$(id -u)" "$SERVICE_PLIST"
  wait_health
  log "installed and loaded launchd service $SERVICE_LABEL ($SERVICE_PLIST)"
}

cmd_uninstall_service() {
  if service_supported; then
    if service_loaded; then
      launchctl bootout "gui/$(id -u)/$SERVICE_LABEL" 2>/dev/null || true
      log "unloaded launchd service $SERVICE_LABEL"
    fi
    rm -f "$SERVICE_PLIST"
  fi
  cmd_down
  log "uninstalled launchd service $SERVICE_LABEL (data and state kept)"
}

cmd_logs() {
  ensure_state_dirs
  if [ "${1:-}" = "-f" ]; then
    tail -f "$LOG_DIR/server.log"
  else
    tail -n 120 "$LOG_DIR/server.log"
  fi
}

case "${1:-}" in
  up) shift; cmd_up "${1:-}" ;;
  install-service) cmd_install_service ;;
  uninstall-service) cmd_uninstall_service ;;
  status) cmd_status ;;
  down) cmd_down ;;
  logs) shift; cmd_logs "${1:-}" ;;
  facet-env) load_env || true; print_facet_env ;;
  mcp-json) print_mcp_json ;;
  _serve) cmd_serve ;;
  *)
    sed -n '2,22p' "$0" | sed 's/^# \{0,1\}//'
    exit 2
    ;;
esac