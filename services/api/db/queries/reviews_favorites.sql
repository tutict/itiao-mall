-- 商品评价与收藏（P0-7）。

-- ============ 评价 ============
-- 下单明细归属校验：明细必须属于该订单（避免用别的订单的明细 ID 张冠李戴）。
-- 返回 product_id（经 skus 反查）：评价按商品聚合，而 order_items 只存了 sku_id。
-- name: GetOrderItemForReview :one
SELECT
    oi.id            AS order_item_id,
    oi.order_id      AS order_id,
    oi.sku_id        AS sku_id,
    oi.title_snapshot AS sku_name,
    s.product_id     AS product_id
FROM order_items oi
JOIN skus s ON s.id = oi.sku_id
WHERE oi.id = sqlc.arg('order_item_id')::uuid
  AND oi.order_id = sqlc.arg('order_id')::uuid
LIMIT 1;

-- 重复评价由 order_item_id 唯一约束拦（并发也安全），调用方把 23505 翻成 409。
-- name: CreateProductReview :one
INSERT INTO product_reviews (order_item_id, order_id, product_id, user_id, rating, content)
VALUES (
    sqlc.arg('order_item_id')::uuid,
    sqlc.arg('order_id')::uuid,
    sqlc.arg('product_id')::uuid,
    sqlc.arg('user_id')::uuid,
    sqlc.arg('rating')::smallint,
    sqlc.arg('content')::text
)
RETURNING *;

-- 商品评价列表（公开）：带规格名（下单时的 title_snapshot），不暴露评价人身份。
-- name: ListProductReviews :many
SELECT
    r.id,
    r.order_item_id,
    r.rating,
    r.content,
    r.created_at,
    oi.title_snapshot AS sku_name
FROM product_reviews r
JOIN order_items oi ON oi.id = r.order_item_id
WHERE r.product_id = sqlc.arg('product_id')::uuid
ORDER BY r.created_at DESC, r.id DESC
LIMIT sqlc.arg('lim')::int OFFSET sqlc.arg('off')::int;

-- name: ProductReviewStats :one
SELECT
    COUNT(*)::bigint AS total,
    COALESCE(AVG(rating), 0)::float8 AS average_rating
FROM product_reviews
WHERE product_id = sqlc.arg('product_id')::uuid;

-- 订单详情用：本单已有的评价（前端按 order_item_id 映射到每条明细）。
-- name: ListOrderReviews :many
SELECT * FROM product_reviews
WHERE order_id = sqlc.arg('order_id')::uuid
ORDER BY created_at, id;

-- ============ 收藏 ============
-- 幂等收藏：已收藏时不报错也不刷新收藏时间。
-- name: AddFavorite :execrows
INSERT INTO user_favorites (user_id, product_id)
VALUES (sqlc.arg('user_id')::uuid, sqlc.arg('product_id')::uuid)
ON CONFLICT (user_id, product_id) DO NOTHING;

-- 幂等取消收藏：没收藏过也返回 0 行，不报错。
-- name: RemoveFavorite :execrows
DELETE FROM user_favorites
WHERE user_id = sqlc.arg('user_id')::uuid
  AND product_id = sqlc.arg('product_id')::uuid;

-- name: IsFavorite :one
SELECT EXISTS (
    SELECT 1 FROM user_favorites
    WHERE user_id = sqlc.arg('user_id')::uuid
      AND product_id = sqlc.arg('product_id')::uuid
) AS favorited;

-- 我的收藏：只列实物商品（数字资源不在商品目录里，收藏时已被拒绝，这里再兜一次）。
-- 价格取 SKU 最低价，与商品列表口径一致。
-- name: ListFavoritesForUser :many
SELECT
    p.id,
    p.title,
    p.status,
    p.cover_url,
    p.category,
    COALESCE(MIN(s.price_cents), 0)::bigint AS min_price_cents,
    (SELECT COUNT(*) FROM product_reviews r WHERE r.product_id = p.id)::bigint AS rating_count,
    COALESCE((SELECT AVG(r.rating) FROM product_reviews r WHERE r.product_id = p.id), 0)::float8 AS rating_avg,
    f.created_at AS favorited_at
FROM user_favorites f
JOIN products p ON p.id = f.product_id
LEFT JOIN skus s ON s.product_id = p.id
WHERE f.user_id = sqlc.arg('user_id')::uuid
  AND p.delivery_type = 'PHYSICAL'
GROUP BY p.id, f.created_at
ORDER BY f.created_at DESC, p.id
LIMIT sqlc.arg('lim')::int OFFSET sqlc.arg('off')::int;

-- name: CountFavoritesForUser :one
SELECT COUNT(*)::bigint
FROM user_favorites f
JOIN products p ON p.id = f.product_id
WHERE f.user_id = sqlc.arg('user_id')::uuid
  AND p.delivery_type = 'PHYSICAL';

-- 商品列表一次取回当前用户收藏了其中哪些商品（详情页用 IsFavorite 单条即可）。
-- 传入的是一页商品的 id 列表；不关心顺序，只用于构造集合。
-- name: ListFavoriteProductIDs :many
SELECT product_id
FROM user_favorites
WHERE user_id = sqlc.arg('user_id')::uuid
  AND product_id = ANY(sqlc.arg('product_ids')::uuid[]);
