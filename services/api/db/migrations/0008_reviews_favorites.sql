-- +goose Up

-- P0-7 用户基础面：商品评价与收藏。
--
-- 评价只能来自「已完成订单」里的明细项（一单一评）：
--   - order_item_id 唯一 = 同一订单明细只能评价一次（并发重复提交由这条唯一约束兜底）；
--   - product_id 冗余存一份，商品详情页按商品聚合评价时不必每次回表 order_items；
--   - 订单/用户/商品/明细全部 ON DELETE CASCADE：评价依附于交易记录，测试清库与
--     账号/商品清理不会被评价行卡住（生产不允许删已成交订单，走不到这里）。
CREATE TABLE product_reviews (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    order_item_id uuid        NOT NULL UNIQUE REFERENCES order_items (id) ON DELETE CASCADE,
    order_id      uuid        NOT NULL REFERENCES orders (id) ON DELETE CASCADE,
    product_id    uuid        NOT NULL REFERENCES products (id) ON DELETE CASCADE,
    user_id       uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    rating        smallint    NOT NULL,
    content       text        NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT product_reviews_rating_check CHECK (rating BETWEEN 1 AND 5),
    CONSTRAINT product_reviews_content_len CHECK (char_length(content) <= 1000)
);

-- 商品详情页按商品分页读评价（最新在前）
CREATE INDEX idx_product_reviews_product_created
    ON product_reviews (product_id, created_at DESC, id);
-- 订单详情页读取本单已有评价（用于标记哪些明细已评）
CREATE INDEX idx_product_reviews_order ON product_reviews (order_id);

-- 收藏：一人一商品一行，重复收藏靠主键幂等（ON CONFLICT DO NOTHING）。
CREATE TABLE user_favorites (
    user_id    uuid        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    product_id uuid        NOT NULL REFERENCES products (id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, product_id)
);

-- 我的收藏列表：按收藏时间倒序
CREATE INDEX idx_user_favorites_user_created
    ON user_favorites (user_id, created_at DESC, product_id);

-- +goose Down
DROP TABLE user_favorites;
DROP TABLE product_reviews;
