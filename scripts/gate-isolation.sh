#!/usr/bin/env bash
# P0-6 隔离环境门禁
#
# 完整门禁里的压测/探针/端到端会**重置并写入数据库**（reset+seed、模块开关改动、
# 下单/退款/评价等）。README 早就写了"完整门禁只能针对可清空的隔离环境运行"，
# 但在此之前没有任何东西拦住"把 DATABASE_URL 指到开发库/生产库后照样跑全量门禁"。
#
# 这个脚本做三件事：
#   1. check      校验目标环境确实是可以清空的隔离环境
#                 - 数据库必须在本机、库名匹配门禁专用库（默认 itiao_gate*）
#                 - 库里必须有显式的隔离标记（gate_meta.environment），
#                   普通开发库/生产库不会有，也不会被自动补上
#                 - Redis 必须在本机、使用专用逻辑库（默认 DB 15）
#                 - 资源存储目录必须显式指向 .tmp/gate* 隔离目录
#                 - 拒绝生产环境与真实 provider（APP_ENV 必须是 dev/local/test，
#                   AUTH_PROVIDER / PAYMENT_PROVIDER 必须是 mock）
#                 scripts/check-all.sh 每次都会先跑 check，不通过不跑后续项。
#   2. provision  重建隔离库 itiao_gate 并写入隔离标记（只允许匹配门禁库名）
#   3. run        一键隔离全量门禁：停旧服务 → 重建专用库并迁移到最新
#                 → 重建 Web 静态产物 → 起服务 → 跑 check-all → 写证据
#                 → 清理服务。证据写入 .workbuddy/gate-evidence/<timestamp>/
#                 （日志 + evidence.json + summary.md，不落生产密码）。
#
# 用法：
#   bash scripts/gate-isolation.sh run            # 全量隔离门禁（11+ 项，约 15 分钟）
#   bash scripts/gate-isolation.sh run --quick    # 隔离环境上的 --quick 门禁
#   DATABASE_URL=... REDIS_DB=15 ... bash scripts/gate-isolation.sh check
#   bash scripts/gate-isolation.sh provision
#
# 退出码：0 = 通过；非 0 = 隔离校验失败或门禁失败（run 透传 check-all 退出码）。
set -uo pipefail

export PATH="/c/Users/tutic/.workbuddy/binaries/PortableGit/versions/1.2.0/usr/bin:/c/Users/tutic/.workbuddy/binaries/PortableGit/versions/1.2.0/bin:$PATH"

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

GATE_DB="${GATE_DB:-itiao_gate}"
GATE_DB_PATTERN="${GATE_DB_PATTERN:-^itiao_gate(_[a-z0-9]+)?$}"
GATE_PG_CONTAINER="${GATE_PG_CONTAINER:-itiao-pg}"
GATE_REDIS_CONTAINER="${GATE_REDIS_CONTAINER:-itiao-redis}"
GATE_REDIS_DB="${GATE_REDIS_DB:-15}"

# 隔离校验的失败项先收集再一次性输出，避免"修一个报一个"。
ERRORS=()

err() { ERRORS+=("$1"); }
hr() { printf '%s\n' "------------------------------------------------------------"; }

resolve_python() {
  if [ -n "${PYTHON_BIN:-}" ]; then
    echo "$PYTHON_BIN"
    return 0
  fi
  local managed="C:/Users/tutic/.workbuddy/binaries/python/versions/3.13.12/python.exe"
  if [ -x "$managed" ]; then
    echo "$managed"
    return 0
  fi
  local c
  for c in python3 python; do
    if command -v "$c" >/dev/null 2>&1; then
      command -v "$c"
      return 0
    fi
  done
  return 1
}

# 解析 postgres URL 的 host/port/db；只接受单层无 query 影响的标准形态。
DB_HOST=""
DB_PORT=""
DB_NAME=""
parse_database_url() {
  local url="${1:-}"
  if [ -z "$url" ]; then
    err "DATABASE_URL 未设置"
    return
  fi
  case "$url" in
    postgres://*|postgresql://*) ;;
    *)
      err "DATABASE_URL 必须以 postgres:// 开头（实际前缀被拒绝）"
      return
      ;;
  esac
  local rest="${url#*://}"
  local authority="${rest%%/*}"
  local dbq="${rest#*/}"
  if [ "$dbq" = "$rest" ]; then
    err "DATABASE_URL 缺少数据库名"
    return
  fi
  DB_NAME="${dbq%%\?*}"
  local hostport="${authority##*@}"
  if [[ "$hostport" =~ ^(\[[^]]+\]|[^:]+):([0-9]+)$ ]]; then
    DB_HOST="${BASH_REMATCH[1]}"
    DB_PORT="${BASH_REMATCH[2]}"
  elif [[ "$hostport" =~ ^(\[[^]]+\]|[^:]+)$ ]]; then
    DB_HOST="$hostport"
    DB_PORT="5432"
  else
    err "无法解析 DATABASE_URL 的主机端口"
  fi
}

is_loopback() {
  case "$1" in
    localhost|127.0.0.1|::1|"[::1]") return 0 ;;
    *) return 1 ;;
  esac
}

check_isolation() {
  ERRORS=()
  local database_url="${DATABASE_URL:-}"
  parse_database_url "$database_url"

  if [ -n "$DB_HOST" ] && ! is_loopback "$DB_HOST"; then
    err "数据库主机必须是本机回环地址（实际 host=$DB_HOST）；隔离门禁拒绝非本机目标"
  fi
  if [ -n "$DB_NAME" ] && ! [[ "$DB_NAME" =~ $GATE_DB_PATTERN ]]; then
    err "数据库名必须匹配门禁专用模式 $GATE_DB_PATTERN（实际 db=$DB_NAME）；普通库不得作为全量门禁目标"
  fi

  # Redis：主机回环 + 独立逻辑库，避免把开发环境的 refresh token / 限流计数一起清掉。
  local redis_addr="${REDIS_ADDR:-localhost:6379}"
  local redis_host="${redis_addr%%:*}"
  if [[ "$redis_addr" == \[* ]]; then
    redis_host="${redis_addr%%]*}]"
  fi
  if ! is_loopback "$redis_host"; then
    err "REDIS_ADDR 必须是本机回环地址（实际 $redis_addr）"
  fi
  if [ "${REDIS_DB:-0}" != "$GATE_REDIS_DB" ]; then
    err "REDIS_DB 必须为门禁专用逻辑库 $GATE_REDIS_DB（实际 ${REDIS_DB:-0}）"
  fi

  # 生产方向的反向保险：门禁环境绝不能是“生产模式”。
  local app_env="${APP_ENV:-dev}"
  case "$app_env" in
    dev|local|test) ;;
    *) err "APP_ENV=$app_env 不是本地/测试环境（只允许 dev/local/test）" ;;
  esac
  if [ "${AUTH_PROVIDER:-mock}" != "mock" ]; then
    err "AUTH_PROVIDER 必须为 mock（实际 ${AUTH_PROVIDER:-}）"
  fi
  if [ "${PAYMENT_PROVIDER:-mock}" != "mock" ]; then
    err "PAYMENT_PROVIDER 必须为 mock（实际 ${PAYMENT_PROVIDER:-}）"
  fi

  # 资源存储不能落进开发目录/共享目录：必须是 .tmp/gate* 下的隔离路径。
  local storage="${RESOURCE_STORAGE_ROOT:-}"
  case "$storage" in
    .tmp/gate*|*/.tmp/gate*|*.tmp\\gate*|*\.tmp\\gate*) ;;
    "")
      err "RESOURCE_STORAGE_ROOT 未设置；必须显式指向隔离目录（例如 .tmp/gate-resources/run-xxx）"
      ;;
    *)
      err "RESOURCE_STORAGE_ROOT=$storage 不在隔离目录 .tmp/gate* 下"
      ;;
  esac

  # 目标库中的显式标记：这是与“恰好名字像测试库的开发库”之间最后一道区分。
  if [ -n "$DB_NAME" ] && [[ "$DB_NAME" =~ $GATE_DB_PATTERN ]]; then
    local marker
    marker="$(docker exec -i "$GATE_PG_CONTAINER" psql -U itiao -d "$DB_NAME" -tAc \
      "select kind from gate_meta.environment where id=1" 2>/dev/null | tr -d '\r' || true)"
    if [ "$marker" != "isolated-gate" ]; then
      err "目标库 $DB_NAME 缺少隔离标记 gate_meta.environment（期望 isolated-gate）；" \
        "先运行 bash scripts/gate-isolation.sh provision（会重建该库），普通库不会被自动标记"
    fi
  fi

  if [ "${#ERRORS[@]}" -gt 0 ]; then
    hr
    printf '隔离环境门禁未通过（%d 项）：\n' "${#ERRORS[@]}" >&2
    local e
    for e in "${ERRORS[@]}"; do
      printf '  - %s\n' "$e" >&2
    done
    cat >&2 <<'EOF'

修法：
  1) 用一键入口自动准备隔离库并跑全量：
       bash scripts/gate-isolation.sh run
     （或 --quick 跳过活服务项：bash scripts/gate-isolation.sh run --quick）
  2) 手动跑时按门禁环境变量：
       export DATABASE_URL="postgres://itiao:itiao@localhost:25432/itiao_gate?sslmode=disable"
       export REDIS_ADDR="localhost:6379" REDIS_DB=15
       export RESOURCE_STORAGE_ROOT=".tmp/gate-resources/manual"
       export APP_ENV=dev AUTH_PROVIDER=mock PAYMENT_PROVIDER=mock
       bash scripts/gate-isolation.sh check
EOF
    return 1
  fi
  printf '隔离环境门禁通过：db=%s@%s:%s redis_db=%s storage=%s\n' \
    "$DB_NAME" "$DB_HOST" "$DB_PORT" "${REDIS_DB:-0}" "$RESOURCE_STORAGE_ROOT"
}

container_port() {
  docker inspect --format "{{(index (index .NetworkSettings.Ports \"$2/tcp\") 0).HostPort}}" "$1" 2>/dev/null | tr -d '\r'
}

provision_db() {
  if ! [[ "$GATE_DB" =~ ^itiao_gate(_[a-z0-9]+)?$ ]]; then
    printf '拒绝重建：GATE_DB=%s 不匹配门禁库命名（itiao_gate*）\n' "$GATE_DB" >&2
    return 1
  fi
  local state
  state="$(docker inspect --format '{{.State.Running}}' "$GATE_PG_CONTAINER" 2>/dev/null | tr -d '\r')"
  if [ "$state" != "true" ]; then
    printf 'PG 容器 %s 未运行 —— 先起依赖：bash scripts/dev-up.sh（或 docker compose up -d）\n' "$GATE_PG_CONTAINER" >&2
    return 1
  fi
  printf '重建隔离库 %s（DROP + CREATE）…\n' "$GATE_DB"
  docker exec -i "$GATE_PG_CONTAINER" psql -U itiao -d postgres -q -v ON_ERROR_STOP=1 \
    -c "DROP DATABASE IF EXISTS \"$GATE_DB\" WITH (FORCE);" || return 1
  docker exec -i "$GATE_PG_CONTAINER" psql -U itiao -d postgres -q -v ON_ERROR_STOP=1 \
    -c "CREATE DATABASE \"$GATE_DB\" OWNER itiao;" || return 1
  docker exec -i "$GATE_PG_CONTAINER" psql -U itiao -d "$GATE_DB" -q -v ON_ERROR_STOP=1 \
    -c "CREATE SCHEMA gate_meta; CREATE TABLE gate_meta.environment (id int PRIMARY KEY CHECK (id=1), kind text NOT NULL, candidate text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now()); INSERT INTO gate_meta.environment(id, kind) VALUES (1, 'isolated-gate');" || return 1
  printf '隔离库就绪：gate_meta.environment=isolated-gate\n'
}

write_evidence() {
  local evidence_dir="$1" started_at="$2" started_epoch="$3" check_code="$4" migration_version="$5"
  local py
  py="$(resolve_python || true)"
  if [ -z "$py" ]; then
    printf '未找到 Python，跳过 evidence.json（日志仍在 %s）\n' "$evidence_dir" >&2
    return 0
  fi
  "$py" - "$evidence_dir" "$started_at" "$started_epoch" "$check_code" "$migration_version" \
    "$GATE_DB" "$DB_HOST" "$DB_PORT" "$REDIS_ADDR" "$REDIS_DB" "$APP_ENV" "${@:6}" <<'PY'
import hashlib, json, os, pathlib, re, subprocess, sys, time

(evidence_dir, started_at, started_epoch, check_code, migration_version,
 gate_db, db_host, db_port, redis_addr, redis_db, app_env, *rest) = sys.argv[1:]
ev = pathlib.Path(evidence_dir)
log = (ev / "check-all.log").read_text(encoding="utf-8", errors="replace") if (ev / "check-all.log").exists() else ""

head = subprocess.run(["git", "rev-parse", "HEAD"], capture_output=True, text=True)
status = subprocess.run(["git", "status", "--porcelain"], capture_output=True, text=True)
dirty = [line for line in status.stdout.splitlines() if line.strip()]
(ev / "git-status.txt").write_text(status.stdout, encoding="utf-8")

def grab(pattern, default=""):
    m = re.search(pattern, log)
    return m.group(0).strip() if m else default

def section(pattern):
    m = re.search(pattern, log)
    return log[m.start():] if m else ""

def section_grab(section_pattern, line_pattern):
    part = section(section_pattern)
    m = re.search(line_pattern, part) if part else None
    return m.group(0).strip() if m else ""

summary = {
    "candidate": {
        "commit": head.stdout.strip() or "unknown",
        "dirtyFiles": len(dirty),
        "worktreeDigest": hashlib.sha256(status.stdout.encode("utf-8")).hexdigest(),
    },
    "startedAt": started_at,
    "durationSeconds": round(time.time() - float(started_epoch), 1),
    "environment": {
        "database": f"{gate_db}@{db_host}:{db_port}",
        "redisDb": redis_db,
        "redisAddr": redis_addr,
        "appEnv": app_env,
        "resourceStorageRoot": os.environ.get("RESOURCE_STORAGE_ROOT", ""),
        "gateArgs": rest,
    },
    "migrationVersion": migration_version,
    "checkAllExitCode": int(check_code),
    "checkAllPassed": int(check_code) == 0,
    "signals": {
        "isolation": grab(r"隔离环境门禁通过：[^\n]+"),
        "goTest": grab(r"PASS=\d+\s+SKIP=\d+[^\n]*"),
        "securityProbe": grab(r"结果\s+PASS=\d+\s+FAIL=\d+\s+WARN=\d+\s+SKIP=\d+"),
        "acceptance": section_grab(r"\[11/\d+\] 用户端端到端验收", r"=== \d+/\d+ 通过[^\n]*"),
        "moduleSmoke": section_grab(r"\[12/\d+\] 模块化冒烟", r"=== \d+/\d+ 通过[^\n]*"),
        "goVuln": grab(r"\d+ 条可达漏洞|0 条可达漏洞|存在\*\*可达\*\*漏洞"),
        "perfGateProof": grab(r"注入劣化时报红[^\n]*"),
    },
    "logs": {
        "dir": str(ev),
        "checkAll": "check-all.log",
        "migrate": "migrate.log",
        "devUp": "dev-up.log",
        "isolation": "isolation-check.log",
    },
}
(ev / "evidence.json").write_text(json.dumps(summary, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

lines = [
    f"# 隔离环境门禁证据 {started_at}",
    "",
    f"- 候选提交：`{summary['candidate']['commit']}`（未提交改动 {len(dirty)} 个文件，工作树摘要 `{summary['candidate']['worktreeDigest'][:16]}`）",
    f"- 隔离库：`{summary['environment']['database']}`，Redis DB `{redis_db}`，APP_ENV `{app_env}`",
    f"- 迁移版本：`{migration_version}`",
    f"- 门禁退出码：`{check_code}`（{'通过' if int(check_code) == 0 else '失败'}），耗时 {summary['durationSeconds']}s",
    "",
    "## 关键信号",
    "",
    "| 项 | 结果 |",
    "| --- | --- |",
]
for k, v in summary["signals"].items():
    lines.append(f"| {k} | {v or '（日志中未找到）'} |")
lines += ["", "完整输出见同目录 `check-all.log` 等日志。", ""]
(ev / "summary.md").write_text("\n".join(lines), encoding="utf-8")
print("\n".join(lines))
PY
}

# 退出清理。状态必须是**全局**的：写进 run_gate 的 local 后，run_gate return 时
# 作用域已结束，EXIT trap 再读它就报 `cleanup_done: unbound variable`（且服务没停）。
GATE_CLEANUP_DONE=0
GATE_EVIDENCE_DIR=""
cleanup_gate() {
  if [ "${GATE_CLEANUP_DONE:-0}" = "0" ]; then
    GATE_CLEANUP_DONE=1
    if [ -n "${GATE_EVIDENCE_DIR:-}" ]; then
      bash scripts/dev-up.sh --stop >"$GATE_EVIDENCE_DIR/stop-after.log" 2>&1 || true
    fi
  fi
}

run_gate() {
  local gate_args=("$@")
  local started_at started_epoch evidence_dir
  started_at="$(date +%Y%m%d-%H%M%S)"
  started_epoch="$(date +%s)"
  evidence_dir=".workbuddy/gate-evidence/${started_at}"
  mkdir -p "$evidence_dir"

  printf '== P0-6 隔离环境门禁（%s）==\n' "$started_at"
  printf '证据目录：%s\n\n' "$evidence_dir"

  # perf.sh 也会 `docker compose up -d` 重建依赖；不带上个人端口覆盖会按仓库的
  # 5432 重建容器，门禁中途连不上刚映射到 25432 的 PG（已踩过）。
  if [ -z "${PG_COMPOSE_OVERRIDE:-}" ] && [ -f ".workbuddy/pg-port-override.yml" ]; then
    export PG_COMPOSE_OVERRIDE=".workbuddy/pg-port-override.yml"
  fi

  # 先把占用 8080/8081 的服务停掉（dev-up --stop 只停由它起的进程，不动 PG/Redis）。
  bash scripts/dev-up.sh --stop >"$evidence_dir/stop-before.log" 2>&1 || true

  if ! provision_db >"$evidence_dir/provision.log" 2>&1; then
    cat "$evidence_dir/provision.log" >&2
    return 1
  fi
  cat "$evidence_dir/provision.log"

  local pg_port redis_port latest_migration
  pg_port="$(container_port "$GATE_PG_CONTAINER" 5432)"
  redis_port="$(container_port "$GATE_REDIS_CONTAINER" 6379)"
  if [ -z "$pg_port" ] || [ -z "$redis_port" ]; then
    printf '拿不到 PG/Redis 映射端口（pg=%s redis=%s）\n' "$pg_port" "$redis_port" >&2
    return 1
  fi
  latest_migration="$(ls services/api/db/migrations/*.sql 2>/dev/null | sed 's#.*/##' | sed 's/_.*//' | sort -n | tail -1)"

  export DATABASE_URL="postgres://itiao:itiao@localhost:${pg_port}/${GATE_DB}?sslmode=disable"
  export REDIS_ADDR="localhost:${redis_port}"
  export REDIS_DB="$GATE_REDIS_DB"
  export RESOURCE_STORAGE_ROOT=".tmp/gate-resources/run-${started_at}"
  export APP_ENV="dev"
  export AUTH_PROVIDER="mock"
  export PAYMENT_PROVIDER="mock"
  export JWT_SECRET="${JWT_SECRET:-dev-only-secret-please-change}"
  export ORDER_PENDING_TTL="${ORDER_PENDING_TTL:-15m}"
  export RATE_LIMIT_MAX="120"
  export RATE_LIMIT_AUTH_MAX="10"
  export LOADTEST_PG_DB="$GATE_DB"
  unset ALLOW_MOCK_PROVIDERS_IN_PROD PPROF_ADDR || true
  # 给 write_evidence 用的 host/port：parse_database_url 写的是本 shell 的全局变量。
  parse_database_url "$DATABASE_URL"

  # 起服务前先自检隔离面（与 check-all 里的那一步同一实现）。
  if ! bash scripts/gate-isolation.sh check >"$evidence_dir/isolation-check.log" 2>&1; then
    cat "$evidence_dir/isolation-check.log" >&2
    return 1
  fi
  cat "$evidence_dir/isolation-check.log"

  printf '\n== 构建 API 并迁移空库 ==\n'
  if ! (cd services/api && go build -o ./bin/api.exe ./cmd/api) >"$evidence_dir/build-api.log" 2>&1; then
    printf 'API 构建失败：\n' >&2; tail -20 "$evidence_dir/build-api.log" >&2; return 1
  fi
  if ! (cd services/api && ./bin/api.exe migrate) >"$evidence_dir/migrate.log" 2>&1; then
    printf '迁移失败：\n' >&2; tail -20 "$evidence_dir/migrate.log" >&2; return 1
  fi
  local actual_version expected_version
  actual_version="$(docker exec -i "$GATE_PG_CONTAINER" psql -U itiao -d "$GATE_DB" -tAc \
    "select max(version_id) from goose_db_version" 2>/dev/null | tr -d '\r' || true)"
  # 迁移文件名是 0008_xxx.sql（前导零），goose 表里 version_id 是整数 8。
  expected_version=$((10#$latest_migration))
  if [ -z "$actual_version" ] || [ "$actual_version" != "$expected_version" ]; then
    printf '迁移版本不符：期望 %s（文件 %s），实际 %s\n' "$expected_version" "$latest_migration" "${actual_version:-读不到}" >&2
    return 1
  fi
  printf '迁移完成：version=%s\n' "$actual_version"

  printf '\n== 重建 Web 静态产物 ==\n'
  if ! (cd apps/app && ./node_modules/.bin/expo export --platform web --output-dir dist-web) \
    >"$evidence_dir/export-web.log" 2>&1; then
    printf 'Web 导出失败：\n' >&2; tail -20 "$evidence_dir/export-web.log" >&2; return 1
  fi

  printf '\n== 启动隔离环境服务 ==\n'
  if ! bash scripts/dev-up.sh >"$evidence_dir/dev-up.log" 2>&1; then
    printf 'dev-up 失败：\n' >&2; tail -25 "$evidence_dir/dev-up.log" >&2
    return 1
  fi

  GATE_EVIDENCE_DIR="$evidence_dir"
  GATE_CLEANUP_DONE=0
  trap cleanup_gate EXIT

  printf '\n== 运行 check-all %s ==\n' "${gate_args[*]:-}"
  local code=0
  bash scripts/check-all.sh "${gate_args[@]}" >"$evidence_dir/check-all.log" 2>&1 || code=$?
  tail -25 "$evidence_dir/check-all.log"

  write_evidence "$evidence_dir" "$started_at" "$started_epoch" "$code" "$actual_version" "${gate_args[@]}" >"$evidence_dir/summary.out" 2>&1 || true
  cat "$evidence_dir/summary.out" 2>/dev/null || true

  printf '\n结果：check-all 退出码 %s，证据在 %s\n' "$code" "$evidence_dir"
  return "$code"
}

ACTION="${1:-}"
case "$ACTION" in
  check)
    check_isolation
    ;;
  provision)
    provision_db
    ;;
  run)
    shift
    run_gate "$@"
    ;;
  *)
    cat >&2 <<EOF
用法：
  bash scripts/gate-isolation.sh check      # 校验当前环境是否可作为全量门禁目标
  bash scripts/gate-isolation.sh provision  # 重建隔离库 ${GATE_DB} 并写入隔离标记
  bash scripts/gate-isolation.sh run [--quick]  # 一键隔离全量门禁并写证据
EOF
    exit 2
    ;;
esac
