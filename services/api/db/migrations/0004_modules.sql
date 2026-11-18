-- +goose Up

-- ==================== 可插拔模块化的状态登记 ====================
--
-- 这三张表回答三个不同粒度的问题，刻意不合并成一张：
--
--   modules         这个模块**默认**开不开？（全局开关 + 灰度百分比）
--   module_features 模块开着，但它内部的**子特性**各自开不开？
--   module_rules    对**某个具体的人**（用户或商户），这个模块开不开？
--
-- 为什么必须是三张而不是一张带 type 列的表：三者的写入频率、变更人、
-- 并发特征完全不同。模块级状态由运维偶尔改；子特性由产品改；
-- 分域规则由运营批量改（一次可能换几百条）。混在一张表里，
-- 「同一 capability 只能启用一个」这种约束就只能靠应用层校验，
-- 而应用层校验在并发下有竞态（见下方部分唯一索引的注释）。
--
-- 声明与状态分离
-- ---------------------------------------------------------
-- 「有哪些模块、有哪些子特性」由 Go 侧的 registry 声明（internal/modules/registry.go），
-- 这里只存**状态**。种子行是声明的镜像，两者由 TestModuleRegistry_MatchesContractAndTable
-- 对账 —— 漏一个种子行会让那条测试红，而不是让模块在运行期静默消失。
--
-- 为什么模块状态不能放环境变量
-- ---------------------------------------------------------
-- 需求是「管理员在后台按需启用或切换」，这要求**运行时生效、不重启**。
-- 环境变量做不到（改它要重启进程），而且会造成「env 说开、DB 说关」的双源不一致。

-- ---------- 模块级默认开关 ----------

CREATE TABLE modules (
    key         text PRIMARY KEY,
    -- capability 是「这一类功能」的标识，不是模块名。两个模块可以满足同一个 capability
    -- （例如将来有两个社区模块），但同一时刻只能启用一个 —— 这就是「切换」的语义。
    -- ext: 前缀是与核心 capability 的命名空间隔离：防止有人建一个 capability 叫 commerce
    -- 的模块，与不可关闭的核心撞车。
    capability  text        NOT NULL,
    name        text        NOT NULL,
    description text        NOT NULL DEFAULT '',
    -- version 只用于排障（「这个部署上的社区模块是 1.0.0 还是 1.2.0」）。
    -- 刻意不做版本协商：那需要一套 core↔module 的兼容矩阵，而当前只有两个模块，
    -- 为它建机制是纯开销。等模块多到真的出现不兼容再说。
    version     text        NOT NULL,
    status      text        NOT NULL DEFAULT 'DISABLED',
    -- 灰度百分比。与 module_rules 的白名单是两套独立机制：
    --   百分比 = 无差别放量，用哈希分桶，不需要逐用户建行；
    --   白名单 = 精确指定，见 module_rules。
    -- 判定顺序是「白名单 > 百分比 > 全局状态」，见 internal/modules/store.go。
    rollout_pct smallint    NOT NULL DEFAULT 0,
    config      jsonb       NOT NULL DEFAULT '{}',
    depends_on  text[]      NOT NULL DEFAULT '{}',
    installed_at timestamptz NOT NULL DEFAULT now(),
    enabled_at  timestamptz,
    updated_at  timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT modules_status_check
        CHECK (status IN ('ENABLED', 'DISABLED', 'DEPRECATED')),
    CONSTRAINT modules_rollout_pct_check
        CHECK (rollout_pct BETWEEN 0 AND 100)
);

-- 同一 capability 同时只允许一个 ENABLED。
--
-- 用**部分唯一索引**而不是应用层校验：两个管理员并发点「启用」时，
-- 应用层的「先查有没有已启用的同 capability 模块」有竞态 ——
-- 两次查询都看到「没有」，然后都写进去。索引是数据库给的真保证，
-- 并发下必然只有一个成功。
--
-- 部分索引（WHERE status = 'ENABLED'）而不是普通唯一索引：
-- 普通索引会禁止同一 capability 存在两行，而 DISABLED 的旧模块必须能留着
-- （它的数据还在，将来可能要重新启用）。
CREATE UNIQUE INDEX modules_one_enabled_per_capability
    ON modules (capability) WHERE status = 'ENABLED';

-- ---------- 模块内子特性开关 ----------

CREATE TABLE module_features (
    module_key text   NOT NULL REFERENCES modules (key) ON DELETE CASCADE,
    -- feature_key 由模块自己定义（如 'autoplay' / 'danmaku'），不是全局枚举 ——
    -- 不同模块的子特性完全不同，强行统一成一个枚举会让每个模块都背一堆用不到的值。
    feature_key text   NOT NULL,
    name        text   NOT NULL,
    description text   NOT NULL DEFAULT '',
    enabled     boolean NOT NULL DEFAULT false,
    config      jsonb  NOT NULL DEFAULT '{}',
    updated_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (module_key, feature_key)
);

-- ON DELETE CASCADE：模块行消失时它的子特性跟着消失。模块本身不做卸载，
-- 所以这条级联在正常路径上永远不会触发；留着是为了将来真做卸载时
-- 不会剩下一堆孤儿行。

-- ---------- 分域覆盖规则 ----------

CREATE TABLE module_rules (
    id         bigserial PRIMARY KEY,
    module_key text   NOT NULL REFERENCES modules (key) ON DELETE CASCADE,
    -- scope 只有 user / merchant 两种，**没有 role**：
    -- 同一调用方只会命中其中一种（一个 token 只有一个角色），
    -- 所以不存在「两条规则同时适用」的歧义，判定不需要优先级。
    -- merchant 的 subject 就是 role=merchant 的 user id（商户在 users 表里）。
    scope      text   NOT NULL,
    subject    text   NOT NULL,
    state      text   NOT NULL,
    note       text   NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT module_rules_scope_check CHECK (scope IN ('user', 'merchant')),
    CONSTRAINT module_rules_state_check CHECK (state IN ('ENABLED', 'DISABLED'))
);

-- 同一调用方对同一模块只能有一条规则。没有这条约束时，
-- 运营两次导入可能给同一个用户留下方向相反的两条规则，而判定结果取决于
-- 读取顺序 —— 那是一个「同一个请求两次结果不同」的不可复现 bug。
CREATE UNIQUE INDEX module_rules_unique ON module_rules (module_key, scope, subject);

-- 判定时的查询形态：按 (module_key, scope, subject) 精确命中。上面的唯一索引已覆盖。
-- 不建按 subject 的反查索引：那是「这个用户被哪些模块特殊对待」的需求，
-- 目前没有调用方，先不建。

-- ---------- 种子：本轮范围内的两个模块 ----------
--
-- 种子是 Go registry 声明的镜像。新增模块时必须同时改 registry 和这里，
-- TestModuleRegistry_MatchesContractAndTable 会抓出不一致。

INSERT INTO modules (key, capability, name, description, version, status, rollout_pct, depends_on) VALUES
    ('community', 'ext:content_feed', '社区', '社区图文与种草内容', '1.0.0', 'DISABLED', 0, '{}'),
    ('video',     'ext:video_feed',   '短视频导购', '短视频与视频化商品讲解', '1.0.0', 'DISABLED', 0, '{}');

INSERT INTO module_features (module_key, feature_key, name, description, enabled) VALUES
    -- 社区：发布需审核默认开。UGC 不过审就上线等于把内容安全交给运气，
    -- 所以这个特性的默认值是 true，关闭它必须是一次显式的运营决策。
    ('community', 'review_required', '发布需审核', '用户发布的图文先进入审核队列', true),
    ('community', 'comment',         '评论',         '允许对社区内容评论',             true),
    ('community', 'like',            '点赞',         '允许对社区内容点赞',             true),
    -- 短视频：自动播放默认开（这是该类功能的既有形态），弹幕默认关
    -- （弹幕是强打扰特性，默认关让用户自己选择）。
    ('video', 'autoplay', '自动播放', '列表内视频自动播放', true),
    ('video', 'danmaku',  '弹幕',     '允许显示与发送弹幕', false),
    ('video', 'comment',  '评论',     '允许对视频评论',     true);

-- +goose Down

DROP TABLE IF EXISTS module_rules;
DROP TABLE IF EXISTS module_features;
DROP TABLE IF EXISTS modules;
