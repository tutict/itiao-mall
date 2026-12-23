-- +goose Up

-- C4：同一用户对同一数字资源可能有多笔已支付订单。
--
-- resources_entitlements 以 (resource_id, user_id) 唯一，后支付的订单会覆盖 order_id
-- （CreatePaidResourceEntitlementsForOrder 的 ON CONFLICT DO UPDATE）。原触发器只按
-- `order_id = NEW.id` 撤权，于是：
--   - 用户先付 A、再付 B，退 B 时触发器把权益撤掉 —— 可 A 仍已支付、权益不该丢；
--   - 若只把 order_id 改指 A，退 A 时又因为 order_id 不匹配而撤不到。
--
-- 改为按「本单包含的资源」逐一定位权益：
--   - 用户还有同资源的其他有效订单（PAID/SHIPPED/COMPLETED/REFUNDING）→ 权益保留，
--     并把 order_id 改指最新那笔，等那笔最终 REFUNDED 时再由本触发器收口；
--   - 没有其他有效订单 → 撤销权益（与原先单笔购买的行为一致）。
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION resources_revoke_entitlements_after_refund() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    rec RECORD;
    remaining_order uuid;
BEGIN
    IF NEW.status = 'REFUNDED' AND OLD.status <> 'REFUNDED' THEN
        FOR rec IN
            SELECT DISTINCT ri.id AS resource_id
            FROM order_items oi
            JOIN resources_items ri ON ri.sku_id = oi.sku_id
            WHERE oi.order_id = NEW.id
        LOOP
            SELECT o.id INTO remaining_order
            FROM orders o
            JOIN order_items oi ON oi.order_id = o.id
            JOIN resources_items ri ON ri.sku_id = oi.sku_id
            WHERE o.user_id = NEW.user_id
              AND ri.id = rec.resource_id
              AND o.id <> NEW.id
              AND o.status IN ('PAID', 'SHIPPED', 'COMPLETED', 'REFUNDING')
            ORDER BY o.created_at DESC, o.id DESC
            LIMIT 1;

            IF remaining_order IS NOT NULL THEN
                UPDATE resources_entitlements
                   SET order_id = remaining_order
                 WHERE resource_id = rec.resource_id
                   AND user_id = NEW.user_id
                   AND revoked_at IS NULL;
            ELSE
                UPDATE resources_entitlements
                   SET revoked_at = COALESCE(revoked_at, now())
                 WHERE resource_id = rec.resource_id
                   AND user_id = NEW.user_id
                   AND revoked_at IS NULL;
            END IF;
        END LOOP;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose Down

-- 恢复 0005 的按 order_id 撤权版本。
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION resources_revoke_entitlements_after_refund() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.status = 'REFUNDED' AND OLD.status <> 'REFUNDED' THEN
        UPDATE resources_entitlements
           SET revoked_at = COALESCE(revoked_at, now())
         WHERE order_id = NEW.id AND revoked_at IS NULL;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
