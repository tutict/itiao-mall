-- +goose Up

-- M5 / S3：把契约里声明的文本上限落进数据库 CHECK。
--
-- docs/openapi/openapi.yaml 给发货与退款字段声明了 maxLength（carrier 50、tracking_no 64、
-- reason 500、reject_reason 500），但生成的 HTTP 层不做运行期校验，service 层原先也只判非空 ——
-- 已审核商户可以塞接近全局 body 上限（~1 MiB）的文本落库并反复回传。
-- 应用层现在用 utf8.RuneCountInString 返回 400；这里用 char_length（按字符数，中文一个字算 1）
-- 兜底防绕过，两边口径一致。
ALTER TABLE orders
    ADD CONSTRAINT orders_shipping_carrier_len CHECK (char_length(shipping_carrier) <= 50),
    ADD CONSTRAINT orders_shipping_tracking_no_len CHECK (char_length(shipping_tracking_no) <= 64);

ALTER TABLE order_refunds
    ADD CONSTRAINT order_refunds_reason_len CHECK (char_length(reason) <= 500),
    ADD CONSTRAINT order_refunds_reject_reason_len CHECK (char_length(reject_reason) <= 500);

-- +goose Down

ALTER TABLE order_refunds
    DROP CONSTRAINT order_refunds_reject_reason_len,
    DROP CONSTRAINT order_refunds_reason_len;
ALTER TABLE orders
    DROP CONSTRAINT orders_shipping_tracking_no_len,
    DROP CONSTRAINT orders_shipping_carrier_len;
