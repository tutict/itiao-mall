#!/usr/bin/env bash
# 契约生成：从 docs/openapi/openapi.yaml 这一份真源，同时生成 Go 服务端接口与 TS 类型。
#
# 生成物全部提交进仓库，`scripts/check-all.sh` 用 `git diff --exit-code` 卡漂移 ——
# 手改生成物会被立刻发现。（仓库目前没有 CI，检查入口是 check-all.sh。）
set -euo pipefail

# 本机 Bash 的 PATH 是断的，先补 PortableGit
_script_dir="${BASH_SOURCE[0]%/*}"
if [ "$_script_dir" = "${BASH_SOURCE[0]}" ]; then _script_dir="."; fi
# shellcheck source=scripts/lib/common.sh
. "$_script_dir/lib/common.sh"
setup_tool_path

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

SPEC="docs/openapi/openapi.yaml"

if [ ! -f "$SPEC" ]; then
  echo "找不到契约文件: $SPEC" >&2
  exit 1
fi

echo "== 1/3 生成 Go 服务端接口 (oapi-codegen) =="
(
  cd services/api
  go tool oapi-codegen --config=../../tools/codegen/config.go.yaml "../../$SPEC"
)
echo "   -> services/api/internal/httpapi/gen/api.gen.go"

echo "== 2/3 生成 TS 类型 (openapi-typescript) =="
# 走自家包装脚本，不直接跑 CLI —— 原因见 tools/codegen/gen-ts-types.cjs 顶部注释：
# TS 7 没有 JS 编译器 API，必须把 `typescript` 劫持到工具侧的 TS 5。
if [ -d "node_modules/openapi-typescript" ] && [ -d "node_modules/typescript5" ]; then
  node tools/codegen/gen-ts-types.cjs "$SPEC" packages/api-contract/src/schema.d.ts
else
  echo "   跳过：缺少 openapi-typescript 或 typescript5。" >&2
  echo "   （lockfile 过旧时按提示补跑一次 pnpm install 即可）" >&2
fi

echo "== 3/3 生成 Go 数据层 (sqlc) =="
# 从 db/queries/*.sql + db/migrations/*.sql 生成 internal/repo。
#
# ★ 这一步曾经不在任何脚本里（R5）：结果是 services/api/internal/repo/modules.sql.go
#   在开发机上生成过、**从未入版本库**，而 service 层照常编译照常跑测试。
#   换一台机器干净检出就是「缺一个文件」，而报错形态是一堆 undefined: repo.ListAllModules
#   —— 排查方向会指向"谁删了文件"，而不是"谁忘了跑生成器"。
#
#   同类的第二形态更隐蔽：有人手改生成物来"修"一个类型不匹配，
#   下一次谁跑 gen.sh 就被静默改回去。
(
  cd services/api
  go tool sqlc generate
)
echo "   -> services/api/internal/repo/{models.go,*.sql.go}"

echo
echo "完成。检查契约/查询是否与生成物一致："
echo "  git diff --exit-code services/api/internal/httpapi/gen packages/api-contract/src/schema.d.ts services/api/internal/repo"
