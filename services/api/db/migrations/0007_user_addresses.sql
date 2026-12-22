-- +goose Up

-- 用户收货地址簿（P0-7）。
--
-- 下单时选中的地址会被**快照**进 orders.shipping_name / shipping_phone /
-- shipping_address（0006 已预留列）；之后修改/删除地址簿不改变历史订单。
-- 因此地址簿本身不做软删除 —— 订单不引用地址 ID，删掉就是真的删掉。
CREATE TABLE user_addresses (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id        uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    recipient_name text        NOT NULL,
    phone          text        NOT NULL,
    region         text        NOT NULL DEFAULT '',
    detail         text        NOT NULL,
    is_default     boolean     NOT NULL DEFAULT false,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT user_addresses_recipient_check CHECK (btrim(recipient_name) <> ''),
    CONSTRAINT user_addresses_detail_check CHECK (btrim(detail) <> ''),
    CONSTRAINT user_addresses_phone_check CHECK (phone ~ '^\+?[0-9][0-9 -]{4,19}$')
);

-- 每个用户最多一个默认地址（0 个也可以：新用户还没填地址）。
-- 依赖这条部分唯一索引兜底，服务层"先清旧默认再设新默认"才不是口头约定。
CREATE UNIQUE INDEX user_addresses_default_uniq
    ON user_addresses (user_id)
    WHERE is_default;

CREATE INDEX idx_user_addresses_user_created
    ON user_addresses (user_id, created_at DESC, id);

-- +goose Down
DROP TABLE user_addresses;
