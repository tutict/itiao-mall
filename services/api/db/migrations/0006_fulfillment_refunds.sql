-- +goose Up

-- 履约与售后：商户维度订单、发货信息、退款单。
--
-- 一张订单只属于一个商户（下单时按商户校验，不允许混合）。这样「按商户履约/结算」
-- 不需要再拆子订单，merchant_id 直接是索引列；历史混合商户订单无法归属单个商户，
-- 回填时留 NULL（只有平台可见），不会凭空塞给某个商户。

ALTER TABLE orders
    ADD COLUMN merchant_id         uuid REFERENCES users (id),
    ADD COLUMN shipping_name       text NOT NULL DEFAULT '',
    ADD COLUMN shipping_phone      text NOT NULL DEFAULT '',
    ADD COLUMN shipping_address    text NOT NULL DEFAULT '',
    ADD COLUMN shipping_carrier    text NOT NULL DEFAULT '',
    ADD COLUMN shipping_tracking_no text NOT NULL DEFAULT '',
    ADD COLUMN shipped_at          timestamptz,
    ADD COLUMN completed_at        timestamptz;

-- 回填：仅当订单内所有明细都属于同一个商户时才归属。
UPDATE orders o
SET merchant_id = sub.merchant_id
FROM (
    SELECT oi.order_id, (array_agg(DISTINCT p.merchant_id))[1] AS merchant_id
    FROM order_items oi
    JOIN skus s ON s.id = oi.sku_id
    JOIN products p ON p.id = s.product_id
    GROUP BY oi.order_id
    HAVING COUNT(DISTINCT p.merchant_id) = 1
) sub
WHERE sub.order_id = o.id;

CREATE INDEX idx_orders_merchant_created
    ON orders (merchant_id, created_at DESC)
    WHERE merchant_id IS NOT NULL;

CREATE TABLE order_refunds (
    id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    refund_no          text        NOT NULL UNIQUE,
    order_id           uuid        NOT NULL REFERENCES orders (id) ON DELETE RESTRICT,
    merchant_id        uuid        NOT NULL REFERENCES users (id),
    user_id            uuid        NOT NULL REFERENCES users (id),
    amount_cents       bigint      NOT NULL,
    reason             text        NOT NULL DEFAULT '',
    status             text        NOT NULL DEFAULT 'REQUESTED',
    -- 驳回/退款失败时订单回退到的状态（申请退款那一刻的 PAID 或 SHIPPED）
    resume_status      text        NOT NULL,
    reject_reason      text        NOT NULL DEFAULT '',
    provider           text        NOT NULL DEFAULT '',
    provider_refund_id text        NOT NULL DEFAULT '',
    reviewed_by        uuid REFERENCES users (id),
    reviewed_at        timestamptz,
    completed_at       timestamptz,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT order_refunds_status_check CHECK (status IN (
        'REQUESTED', 'PROCESSING', 'SUCCEEDED', 'REJECTED', 'FAILED'
    )),
    CONSTRAINT order_refunds_resume_check CHECK (resume_status IN ('PAID', 'SHIPPED')),
    CONSTRAINT order_refunds_amount_pos CHECK (amount_cents > 0)
);

-- 同一订单同时只允许一个进行中的退款申请：并发重复提交由这条部分唯一索引兜底。
CREATE UNIQUE INDEX order_refunds_active_order_uniq
    ON order_refunds (order_id)
    WHERE status IN ('REQUESTED', 'PROCESSING');
CREATE INDEX idx_order_refunds_merchant_created
    ON order_refunds (merchant_id, created_at DESC);
CREATE INDEX idx_order_refunds_user_order
    ON order_refunds (user_id, order_id, created_at DESC);

-- +goose Down

DROP TABLE order_refunds;
DROP INDEX idx_orders_merchant_created;
ALTER TABLE orders
    DROP COLUMN completed_at,
    DROP COLUMN shipped_at,
    DROP COLUMN shipping_tracking_no,
    DROP COLUMN shipping_carrier,
    DROP COLUMN shipping_address,
    DROP COLUMN shipping_phone,
    DROP COLUMN shipping_name,
    DROP COLUMN merchant_id;
