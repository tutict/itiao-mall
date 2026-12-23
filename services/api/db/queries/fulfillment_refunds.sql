-- 履约（商户发货/确认收货/取消）与退款售后查询。

-- ============ 订单状态流转 ============
-- ★ 订单状态唯一写入口：带 from_status 的 CAS。
-- 影响行数为 0 表示当前状态已不是 from_status（并发或非法流转），由调用方按
-- ErrInvalidTransition 处理。所有状态补偿动作（释放库存、撤权触发器）都只在
-- 这条 UPDATE 成功之后、同一事务内执行。
-- name: TransitionOrder :one
UPDATE orders
SET status = sqlc.arg('to_status')::text,
    updated_at = now(),
    paid_at = CASE
        WHEN sqlc.arg('to_status')::text = 'PAID' AND paid_at IS NULL THEN now()
        ELSE paid_at
    END,
    cancelled_at = CASE
        WHEN sqlc.arg('to_status')::text = 'CANCELLED' AND cancelled_at IS NULL THEN now()
        ELSE cancelled_at
    END,
    shipped_at = CASE
        WHEN sqlc.arg('to_status')::text = 'SHIPPED' AND shipped_at IS NULL THEN now()
        ELSE shipped_at
    END,
    completed_at = CASE
        WHEN sqlc.arg('to_status')::text = 'COMPLETED' AND completed_at IS NULL THEN now()
        ELSE completed_at
    END
WHERE id = sqlc.arg('id')::uuid
  AND status = sqlc.arg('from_status')::text
RETURNING *;

-- 发货前写入物流信息；与状态流转同事务，状态流转失败则一起回滚。
-- name: SetOrderShipping :exec
UPDATE orders
SET shipping_name = sqlc.arg('shipping_name'),
    shipping_phone = sqlc.arg('shipping_phone'),
    shipping_address = sqlc.arg('shipping_address'),
    shipping_carrier = sqlc.arg('shipping_carrier'),
    shipping_tracking_no = sqlc.arg('shipping_tracking_no'),
    updated_at = now()
WHERE id = sqlc.arg('id')::uuid
  AND merchant_id = sqlc.arg('merchant_id')::uuid;

-- 取消订单释放库存：只需实物明细（数字资源下单时未扣库存）。
-- name: ListOrderItemsForStockRelease :many
SELECT oi.sku_id, oi.qty
FROM order_items oi
JOIN skus s ON s.id = oi.sku_id
JOIN products p ON p.id = s.product_id
WHERE oi.order_id = sqlc.arg('order_id')::uuid
  AND p.delivery_type = 'PHYSICAL'
ORDER BY oi.id;

-- ============ 商户订单 ============
-- name: ListOrdersForMerchant :many
SELECT * FROM orders
WHERE merchant_id = sqlc.arg('merchant_id')::uuid
  AND (sqlc.narg('status')::text IS NULL OR status = sqlc.narg('status')::text)
ORDER BY created_at DESC, id
LIMIT sqlc.arg('lim')::int OFFSET sqlc.arg('off')::int;

-- name: CountOrdersForMerchant :one
SELECT COUNT(*)::bigint FROM orders
WHERE merchant_id = sqlc.arg('merchant_id')::uuid
  AND (sqlc.narg('status')::text IS NULL OR status = sqlc.narg('status')::text);

-- 商户读单：跨商户一律返回 ErrNoRows（上层转 404，不泄露订单是否存在）。
-- name: GetOrderForMerchant :one
SELECT * FROM orders
WHERE id = sqlc.arg('id')::uuid AND merchant_id = sqlc.arg('merchant_id')::uuid
LIMIT 1;

-- ============ 退款售后 ============
-- name: CreateOrderRefund :one
INSERT INTO order_refunds (refund_no, order_id, merchant_id, user_id, amount_cents, reason, status, resume_status)
VALUES (
    sqlc.arg('refund_no'),
    sqlc.arg('order_id')::uuid,
    sqlc.arg('merchant_id')::uuid,
    sqlc.arg('user_id')::uuid,
    sqlc.arg('amount_cents')::bigint,
    sqlc.arg('reason'),
    sqlc.arg('status'),
    sqlc.arg('resume_status')
)
RETURNING *;

-- name: GetRefundByID :one
SELECT * FROM order_refunds WHERE id = sqlc.arg('id')::uuid LIMIT 1;

-- name: GetActiveRefundForOrder :one
SELECT * FROM order_refunds
WHERE order_id = sqlc.arg('order_id')::uuid
  AND status IN ('REQUESTED', 'PROCESSING')
ORDER BY created_at DESC, id DESC
LIMIT 1;

-- name: GetLatestRefundForUserOrder :one
SELECT * FROM order_refunds
WHERE order_id = sqlc.arg('order_id')::uuid AND user_id = sqlc.arg('user_id')::uuid
ORDER BY created_at DESC, id DESC
LIMIT 1;

-- name: ListRefundsForMerchant :many
SELECT * FROM order_refunds
WHERE merchant_id = sqlc.arg('merchant_id')::uuid
  AND (sqlc.narg('statuses')::text[] IS NULL OR status = ANY(sqlc.narg('statuses')::text[]))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg('lim')::int OFFSET sqlc.arg('off')::int;

-- name: CountRefundsForMerchant :one
SELECT COUNT(*)::bigint FROM order_refunds
WHERE merchant_id = sqlc.arg('merchant_id')::uuid
  AND (sqlc.narg('statuses')::text[] IS NULL OR status = ANY(sqlc.narg('statuses')::text[]));

-- name: ListAllRefunds :many
SELECT * FROM order_refunds
WHERE (sqlc.narg('statuses')::text[] IS NULL OR status = ANY(sqlc.narg('statuses')::text[]))
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg('lim')::int OFFSET sqlc.arg('off')::int;

-- name: CountAllRefunds :one
SELECT COUNT(*)::bigint FROM order_refunds
WHERE (sqlc.narg('statuses')::text[] IS NULL OR status = ANY(sqlc.narg('statuses')::text[]));

-- 补偿扫描候选：进入 PROCESSING 早于 reviewed_before 仍无终态的退款单
-- （渠道调用出错、或渠道成功但本地落盘前进程中断）。由后台 worker 用同一 refund_no 幂等重放。
-- name: ListStaleProcessingRefunds :many
SELECT * FROM order_refunds
WHERE status = 'PROCESSING'
  AND reviewed_at IS NOT NULL
  AND reviewed_at < sqlc.arg('reviewed_before')
ORDER BY reviewed_at, id
LIMIT sqlc.arg('lim')::int;

-- 商户/平台裁决：REQUESTED → PROCESSING（同意，进入渠道退款）或 REJECTED（驳回）。
-- name: BeginRefundProcessing :one
UPDATE order_refunds
SET status = 'PROCESSING', reviewed_by = sqlc.arg('reviewed_by')::uuid,
    reviewed_at = now(), updated_at = now()
WHERE id = sqlc.arg('id')::uuid AND status = 'REQUESTED'
RETURNING *;

-- name: RejectRefund :one
UPDATE order_refunds
SET status = 'REJECTED', reject_reason = sqlc.arg('reject_reason'),
    reviewed_by = sqlc.arg('reviewed_by')::uuid, reviewed_at = now(),
    completed_at = now(), updated_at = now()
WHERE id = sqlc.arg('id')::uuid AND status = 'REQUESTED'
RETURNING *;

-- name: FinishRefundSuccess :one
UPDATE order_refunds
SET status = 'SUCCEEDED', provider = sqlc.arg('provider'), provider_refund_id = sqlc.arg('provider_refund_id'),
    completed_at = now(), updated_at = now()
WHERE id = sqlc.arg('id')::uuid AND status = 'PROCESSING'
RETURNING *;

-- name: FinishRefundFailed :one
UPDATE order_refunds
SET status = 'FAILED', provider = sqlc.arg('provider'), provider_refund_id = sqlc.arg('provider_refund_id'),
    completed_at = now(), updated_at = now()
WHERE id = sqlc.arg('id')::uuid AND status = 'PROCESSING'
RETURNING *;
