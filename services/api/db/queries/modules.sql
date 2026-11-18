-- 模块化：模块状态、子特性开关、分域规则的读写。
--
-- 三条贯穿本文件的规矩：
--   1. **启动加载用全量查询，不用按 key 逐条查。** 模块状态要在每个请求的路径上
--      被读到（moduleGate），而 pprof 已经证明每请求一次 Redis 往返（364µs）
--      就是 10k QPS 的天花板。所以状态在启动时一次性全量进内存，
--      之后只查快照；这里的全量查询只跑一次。
--   2. **改状态一律带模块 key 精确定位**，不用 LIKE 或前缀匹配。
--   3. **规则的替换是「先删后插」而不是逐条 diff**：整体替换由调用方在一个事务里做，
--      这里只提供原子步骤。diff 会出现「删了又插回同一条」的中间态，
--      而那个中间态在并发下会被另一个请求读到。

-- ============ 启动全量加载 ============

-- 启动时把全部模块读进内存。刻意 SELECT * 而不是按需取字段：
-- 这张表只有几行，字段数的差别可以忽略，而少一个字段就意味着
-- 将来新增字段时要记得回来改这里。
-- name: ListAllModules :many
SELECT key, capability, name, description, version, status, rollout_pct, config,
       depends_on, installed_at, enabled_at, updated_at
FROM modules
ORDER BY key;

-- name: ListAllModuleFeatures :many
SELECT module_key, feature_key, name, description, enabled, config, updated_at
FROM module_features
ORDER BY module_key, feature_key;

-- name: ListAllModuleRules :many
SELECT id, module_key, scope, subject, state, note, created_at, updated_at
FROM module_rules
ORDER BY module_key, scope, subject;

-- ============ 管理端：查询 ============

-- name: GetModuleByKey :one
SELECT key, capability, name, description, version, status, rollout_pct, config,
       depends_on, installed_at, enabled_at, updated_at
FROM modules
WHERE key = sqlc.arg('key');

-- 「切换」冲突时的取证查询：同一个 capability 下现在已经启用了哪个模块。
-- 报 409 时必须告诉运营「社区模块已经开着，要先关掉它」——
-- 只说「冲突」会让他以为系统坏了。
-- name: GetEnabledModuleByCapability :one
SELECT key, name
FROM modules
WHERE capability = sqlc.arg('capability') AND status = 'ENABLED';

-- name: ListModuleRulesByModule :many
SELECT id, module_key, scope, subject, state, note, created_at, updated_at
FROM module_rules
WHERE module_key = sqlc.arg('module_key')
ORDER BY scope, subject;

-- ============ 管理端：改模块级状态 ============

-- 启用时刻单独记一列（enabled_at），因为「什么时候开的」是运营复盘时
-- 第一个要问的问题，而 updated_at 会被任何无关改动刷掉。
-- CASE 而不是无条件写 now()：关闭时保留上一次的开启时间，
-- 反复开关之后还能看出「这个模块历史上被启用过」。
-- name: SetModuleStatus :exec
UPDATE modules
SET status = sqlc.arg('status'),
    enabled_at = CASE WHEN sqlc.arg('status')::text = 'ENABLED' THEN now() ELSE enabled_at END,
    updated_at = now()
WHERE key = sqlc.arg('key');

-- name: SetModuleRolloutPct :exec
UPDATE modules
SET rollout_pct = sqlc.arg('rollout_pct'), updated_at = now()
WHERE key = sqlc.arg('key');

-- name: SetModuleConfig :exec
UPDATE modules
SET config = sqlc.arg('config'), updated_at = now()
WHERE key = sqlc.arg('key');

-- ============ 管理端：改子特性 ============

-- 用 UPSERT 而不是先查后写：管理端批量下发子特性时，
-- 「这一行到底存不存在」不该由调用方判断 —— 判断错一次就是丢一个开关。
-- ON CONFLICT 只更新 enabled，不动 name/description/config：
-- 后两者是声明（由 registry 镜像而来），不该被一次状态变更改写。
-- name: UpsertModuleFeature :exec
INSERT INTO module_features (module_key, feature_key, name, description, enabled, config, updated_at)
VALUES (sqlc.arg('module_key'), sqlc.arg('feature_key'), sqlc.arg('name'),
        sqlc.arg('description'), sqlc.arg('enabled'), sqlc.arg('config'), now())
ON CONFLICT (module_key, feature_key) DO UPDATE
SET enabled = EXCLUDED.enabled, updated_at = now();

-- ============ 管理端：改分域规则 ============

-- 整体替换的两个原子步骤，由 service 层放在同一个事务里。
-- name: DeleteModuleRulesByModule :exec
DELETE FROM module_rules WHERE module_key = sqlc.arg('module_key');

-- name: InsertModuleRule :exec
INSERT INTO module_rules (module_key, scope, subject, state, note)
VALUES (sqlc.arg('module_key'), sqlc.arg('scope'), sqlc.arg('subject'),
        sqlc.arg('state'), sqlc.arg('note'));
