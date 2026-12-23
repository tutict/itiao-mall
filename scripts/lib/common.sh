#!/usr/bin/env bash
# 仓库脚本共用的小工具。以下四类"本机环境假设"只在**这一个文件**里出现：
#   1. setup_tool_path   —— 补齐 PortableGit / Go 的 PATH（本机 Bash 工具给的 PATH 是断的）
#   2. resolve_python    —— 找 Python 解释器（PYTHON_BIN → 托管版 → PATH 上的 python3/python）
#   3. pg_db_from_url    —— 从 DATABASE_URL 取库名（避免 reset 打错库）
#   4. clear_rate_limit_keys —— 清限流计数键（必须带 -n 逻辑库）
#
# 这些函数原先在 check-all / dev-up / gate-isolation / verify-perf-gate / perf /
# probe-capacity / profile-api 里各有一份，且每份都写死了某个用户名的绝对路径；
# 换台机器或换个用户名，脚本会在中段以看不懂的方式失败。集中在这里后，只有
# 本文件需要知道"托管目录通常长什么样"，且全部基于 $HOME / 环境变量，不再写死人名。
#
# 用法（脚本开头，早于 `ROOT="$(cd "$(dirname ...)"`）：
#   _script_dir="${BASH_SOURCE[0]%/*}"
#   if [ "$_script_dir" = "${BASH_SOURCE[0]}" ]; then _script_dir="."; fi
#   . "$_script_dir/lib/common.sh"
#   setup_tool_path

# 把目录前置进 PATH（目录不存在或已在 PATH 里则不动）。
_prepend_path_if_dir() {
  local dir="${1:-}"
  [ -n "$dir" ] || return 0
  [ -d "$dir" ] || return 0
  case ":$PATH:" in
    *":$dir:"*) ;;
    *) PATH="$dir:$PATH" ;;
  esac
  return 0
}

# 补齐本机工具链的 PATH：
#   - PortableGit：WORKBUDDY_BINARIES/PortableGit/versions/*（取版本号最大的一个），
#     也可用 PORTABLE_GIT_HOME 直接指定；
#   - Go：GO_BIN_DIR（默认 /c/Program Files/Go/bin）。
# 在干净 CI / 普通 Linux 上这些目录都不存在，函数是 no-op，不会报错。
setup_tool_path() {
  local git_home="${PORTABLE_GIT_HOME:-}"
  if [ -z "$git_home" ]; then
    local versions="${WORKBUDDY_BINARIES:-$HOME/.workbuddy/binaries}/PortableGit/versions"
    local d
    if [ -d "$versions" ]; then
      for d in "$versions"/*; do
        if [ -d "$d/usr/bin" ]; then
          git_home="$d"
        fi
      done
    fi
  fi
  if [ -n "$git_home" ]; then
    _prepend_path_if_dir "$git_home/usr/bin"
    _prepend_path_if_dir "$git_home/bin"
  fi
  _prepend_path_if_dir "${GO_BIN_DIR:-/c/Program Files/Go/bin}"
  export PATH
}

# 解析一个可用的 Python 解释器：
#   PYTHON_BIN 显式指定 → 托管版（$WORKBUDDY_BINARIES/python/versions/*，取最新）→ PATH。
# 找不到返回 1，调用方负责报错提示。
resolve_python() {
  if [ -n "${PYTHON_BIN:-}" ]; then
    echo "$PYTHON_BIN"
    return 0
  fi
  local versions="${WORKBUDDY_BINARIES:-$HOME/.workbuddy/binaries}/python/versions"
  local managed=""
  local d
  if [ -d "$versions" ]; then
    for d in "$versions"/*; do
      if [ -x "$d/python.exe" ]; then
        managed="$d/python.exe"
      elif [ -x "$d/bin/python3" ]; then
        managed="$d/bin/python3"
      fi
    done
  fi
  if [ -n "$managed" ]; then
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

# 从 postgres URL 取库名（去掉 ?query 后取最后一段路径）。
pg_db_from_url() {
  local u="${1:-}"
  [ -n "$u" ] || return 0
  u="${u%%\?*}"
  printf '%s' "${u##*/}"
}

# 清理指定 Redis 逻辑库里的限流计数键，stdout 只输出删除个数。
#   clear_rate_limit_keys <container> <db> [pattern]
# 两个必须显式传入的点：
#   - `-n "$db"`：漏了就会清 DB 0，而隔离门禁用的是 DB 15，打印"已清 0 个"看起来正常；
#   - 逐键 DEL：Windows 下 xargs 传大环境块会 `environment is too large for exec`；
#     `docker exec -i` 会读走 while 的 here-string，DEL 时 stdin 必须指到 /dev/null。
clear_rate_limit_keys() {
  local container="$1" db="$2" pattern="${3:-rl:*}"
  local keys k deleted=0
  keys="$(docker exec -i "$container" redis-cli -n "$db" --scan --pattern "$pattern" 2>/dev/null | tr -d '\r' || true)"
  if [ -n "$keys" ]; then
    while IFS= read -r k; do
      [ -n "$k" ] || continue
      if [ "$(docker exec -i "$container" redis-cli -n "$db" DEL "$k" </dev/null 2>/dev/null | tr -d '\r')" = "1" ]; then
        deleted=$((deleted + 1))
      fi
    done <<< "$keys"
  fi
  printf '%s' "$deleted"
}
