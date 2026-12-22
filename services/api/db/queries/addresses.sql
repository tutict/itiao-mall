-- 用户收货地址簿（P0-7）。
--
-- 地址簿的所有写操作都先锁住用户行（LockUserForAddress），把同一用户的
-- 并发写串行化：否则两个并发请求可能同时判断"当前没有默认地址"然后各自插入
-- is_default=true，撞上 user_addresses_default_uniq（表现为偶发 500）；
-- 或者并发新增时同时通过 20 条上限的计数检查。锁与写在同一事务里。
-- 订单不引用地址 ID（收货信息是快照），所以删除地址不需要检查订单引用。

-- name: LockUserForAddress :one
SELECT id FROM users WHERE id = sqlc.arg('id')::uuid FOR UPDATE;

-- name: ListAddressesForUser :many
SELECT * FROM user_addresses
WHERE user_id = sqlc.arg('user_id')::uuid
ORDER BY is_default DESC, created_at DESC, id;

-- name: CountAddressesForUser :one
SELECT COUNT(*)::bigint FROM user_addresses
WHERE user_id = sqlc.arg('user_id')::uuid;

-- 按 (id, user_id) 查：跨用户访问一律 ErrNoRows → 上层转 404。
-- name: GetAddressForUser :one
SELECT * FROM user_addresses
WHERE id = sqlc.arg('id')::uuid AND user_id = sqlc.arg('user_id')::uuid
LIMIT 1;

-- name: GetDefaultAddressForUser :one
SELECT * FROM user_addresses
WHERE user_id = sqlc.arg('user_id')::uuid AND is_default
LIMIT 1;

-- name: CreateAddress :one
INSERT INTO user_addresses (user_id, recipient_name, phone, region, detail, is_default)
VALUES (
    sqlc.arg('user_id')::uuid,
    sqlc.arg('recipient_name'),
    sqlc.arg('phone'),
    sqlc.arg('region'),
    sqlc.arg('detail'),
    sqlc.arg('is_default')::boolean
)
RETURNING *;

-- 更新内容不改 is_default（默认地址只能通过新增/设默认/删除默认后的自动提升改变）。
-- name: UpdateAddressForUser :one
UPDATE user_addresses
SET recipient_name = sqlc.arg('recipient_name'),
    phone = sqlc.arg('phone'),
    region = sqlc.arg('region'),
    detail = sqlc.arg('detail'),
    updated_at = now()
WHERE id = sqlc.arg('id')::uuid AND user_id = sqlc.arg('user_id')::uuid
RETURNING *;

-- name: DeleteAddressForUser :execrows
DELETE FROM user_addresses
WHERE id = sqlc.arg('id')::uuid AND user_id = sqlc.arg('user_id')::uuid;

-- name: ClearDefaultAddress :exec
UPDATE user_addresses
SET is_default = false, updated_at = now()
WHERE user_id = sqlc.arg('user_id')::uuid AND is_default;

-- name: SetAddressDefault :one
UPDATE user_addresses
SET is_default = true, updated_at = now()
WHERE id = sqlc.arg('id')::uuid AND user_id = sqlc.arg('user_id')::uuid
RETURNING *;

-- 删除默认地址后把最新的一条提升为默认（NOT EXISTS 保证不会二次设默认）。
-- name: PromoteNewestAddressDefault :execrows
UPDATE user_addresses
SET is_default = true, updated_at = now()
WHERE id = (
    SELECT id FROM user_addresses
    WHERE user_id = sqlc.arg('user_id')::uuid
    ORDER BY created_at DESC, id DESC
    LIMIT 1
)
AND NOT EXISTS (
    SELECT 1 FROM user_addresses
    WHERE user_id = sqlc.arg('user_id')::uuid AND is_default
);
