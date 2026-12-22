-- Resource catalog, scanning, review, download rights and audit.

-- name: CreateDigitalProduct :one
INSERT INTO products (merchant_id, title, description, category, cover_url, status, delivery_type)
SELECT mp.user_id, sqlc.arg('title'), sqlc.arg('description'), sqlc.arg('category'),
       sqlc.arg('cover_url'), 'DRAFT', 'DIGITAL'
FROM merchant_profiles mp
WHERE mp.user_id = sqlc.arg('merchant_id')::uuid AND mp.status = 'APPROVED'
RETURNING *;

-- name: CreateDigitalSku :one
INSERT INTO skus (product_id, name, price_cents, stock)
SELECT p.id, sqlc.arg('name'), sqlc.arg('price_cents')::bigint, 0
FROM products p
JOIN merchant_profiles mp ON mp.user_id = p.merchant_id AND mp.status = 'APPROVED'
WHERE p.id = sqlc.arg('product_id')::uuid AND p.delivery_type = 'DIGITAL'
RETURNING *;

-- name: GetSkuForOrder :one
SELECT s.id, s.product_id, s.name, s.price_cents, s.stock, s.created_at, s.updated_at,
       p.delivery_type, p.merchant_id
FROM skus s JOIN products p ON p.id = s.product_id
WHERE s.id = sqlc.arg('sku_id')::uuid;

-- name: CreateResourceDraft :one
INSERT INTO resources_items (merchant_id, product_id, sku_id)
SELECT mp.user_id, p.id, s.id
FROM products p
JOIN skus s ON s.id = sqlc.arg('sku_id')::uuid AND s.product_id = p.id
JOIN merchant_profiles mp ON mp.user_id = p.merchant_id AND mp.status = 'APPROVED'
WHERE p.id = sqlc.arg('product_id')::uuid
  AND p.merchant_id = sqlc.arg('merchant_id')::uuid AND p.delivery_type = 'DIGITAL'
RETURNING *;

-- name: GetResource :one
SELECT ri.*, p.title, p.description, p.category, p.cover_url, p.status AS product_status,
       s.name AS sku_name, s.price_cents, mp.shop_name, mp.status AS merchant_status
FROM resources_items ri
JOIN products p ON p.id = ri.product_id
JOIN skus s ON s.id = ri.sku_id AND s.product_id = ri.product_id
JOIN merchant_profiles mp ON mp.user_id = ri.merchant_id
WHERE ri.id = sqlc.arg('id')::uuid;

-- name: GetResourceForMerchant :one
SELECT ri.*, p.title, p.description, p.category, p.cover_url, p.status AS product_status,
       s.name AS sku_name, s.price_cents, mp.shop_name
FROM resources_items ri
JOIN products p ON p.id = ri.product_id
JOIN skus s ON s.id = ri.sku_id AND s.product_id = ri.product_id
JOIN merchant_profiles mp ON mp.user_id = ri.merchant_id
WHERE ri.id = sqlc.arg('id')::uuid AND ri.merchant_id = sqlc.arg('merchant_id')::uuid;

-- name: GetResourceUploadTarget :one
SELECT ri.status
FROM resources_items ri
JOIN products p ON p.id = ri.product_id AND p.merchant_id = ri.merchant_id AND p.delivery_type = 'DIGITAL'
JOIN merchant_profiles mp ON mp.user_id = ri.merchant_id AND mp.status = 'APPROVED'
WHERE ri.id = sqlc.arg('id')::uuid
  AND ri.merchant_id = sqlc.arg('merchant_id')::uuid;

-- name: GetResourceScanState :one
SELECT status, object_key, file_size_bytes, sha256
FROM resources_items
WHERE id = sqlc.arg('resource_id')::uuid;

-- name: ListPublicResources :many
SELECT ri.id, ri.product_id, ri.sku_id, ri.status, ri.original_filename,
       ri.file_size_bytes, ri.created_at, p.title, p.description, p.category, p.cover_url,
       s.price_cents, mp.shop_name
FROM resources_items ri
JOIN products p ON p.id = ri.product_id AND p.status = 'ON_SALE' AND p.delivery_type = 'DIGITAL'
JOIN skus s ON s.id = ri.sku_id AND s.product_id = ri.product_id
JOIN merchant_profiles mp ON mp.user_id = ri.merchant_id AND mp.status = 'APPROVED'
WHERE ri.status = 'PUBLISHED'
  AND (sqlc.narg('q')::text IS NULL OR p.title ILIKE '%' || sqlc.narg('q')::text || '%')
  AND (sqlc.narg('category')::text IS NULL OR p.category = sqlc.narg('category')::text)
ORDER BY ri.created_at DESC, ri.id DESC
LIMIT sqlc.arg('lim')::int OFFSET sqlc.arg('off')::int;

-- name: CountPublicResources :one
SELECT COUNT(*)::bigint
FROM resources_items ri
JOIN products p ON p.id = ri.product_id AND p.status = 'ON_SALE' AND p.delivery_type = 'DIGITAL'
JOIN merchant_profiles mp ON mp.user_id = ri.merchant_id AND mp.status = 'APPROVED'
WHERE ri.status = 'PUBLISHED'
  AND (sqlc.narg('q')::text IS NULL OR p.title ILIKE '%' || sqlc.narg('q')::text || '%')
  AND (sqlc.narg('category')::text IS NULL OR p.category = sqlc.narg('category')::text);

-- name: ListMerchantResources :many
SELECT ri.*, p.title, p.description, p.category, p.cover_url, p.status AS product_status,
       s.name AS sku_name, s.price_cents, mp.shop_name
FROM resources_items ri
JOIN products p ON p.id = ri.product_id
JOIN skus s ON s.id = ri.sku_id AND s.product_id = ri.product_id
JOIN merchant_profiles mp ON mp.user_id = ri.merchant_id
WHERE ri.merchant_id = sqlc.arg('merchant_id')::uuid
  AND (sqlc.narg('status')::text IS NULL OR ri.status = sqlc.narg('status')::text)
ORDER BY ri.updated_at DESC, ri.id DESC
LIMIT sqlc.arg('lim')::int OFFSET sqlc.arg('off')::int;

-- name: CountMerchantResources :one
SELECT COUNT(*)::bigint FROM resources_items ri
WHERE ri.merchant_id = sqlc.arg('merchant_id')::uuid
  AND (sqlc.narg('status')::text IS NULL OR ri.status = sqlc.narg('status')::text);

-- name: ListResourcesForReview :many
SELECT ri.*, p.title, p.description, p.category, p.cover_url, p.status AS product_status,
       s.name AS sku_name, s.price_cents, mp.shop_name
FROM resources_items ri
JOIN products p ON p.id = ri.product_id
JOIN skus s ON s.id = ri.sku_id AND s.product_id = ri.product_id
JOIN merchant_profiles mp ON mp.user_id = ri.merchant_id
WHERE (sqlc.narg('status')::text IS NULL OR ri.status = sqlc.narg('status')::text)
ORDER BY ri.updated_at, ri.id
LIMIT sqlc.arg('lim')::int OFFSET sqlc.arg('off')::int;

-- name: CountResourcesForReview :one
SELECT COUNT(*)::bigint FROM resources_items ri
WHERE (sqlc.narg('status')::text IS NULL OR ri.status = sqlc.narg('status')::text);

-- name: SetResourceScanning :one
UPDATE resources_items
SET status = 'SCANNING', object_key = sqlc.arg('object_key'),
    original_filename = sqlc.arg('original_filename'),
    content_type = sqlc.arg('content_type'), file_size_bytes = sqlc.arg('file_size_bytes')::bigint,
    sha256 = sqlc.arg('sha256'), scan_status = 'PENDING', scan_error = '',
    reject_reason = '', version = version + 1, updated_at = now()
WHERE id = sqlc.arg('id')::uuid AND merchant_id = sqlc.arg('merchant_id')::uuid
  AND status IN ('DRAFT', 'SCAN_FAILED', 'READY_FOR_REVIEW', 'REJECTED')
  AND EXISTS (
      SELECT 1 FROM merchant_profiles mp
      WHERE mp.user_id = resources_items.merchant_id AND mp.status = 'APPROVED'
  )
RETURNING *;

-- name: CreateResourceScanJob :one
INSERT INTO resources_scan_jobs (resource_id, object_key)
VALUES (sqlc.arg('resource_id')::uuid, sqlc.arg('object_key'))
RETURNING *;

-- name: ClaimResourceScanJob :one
WITH candidate AS (
    SELECT id FROM resources_scan_jobs
    WHERE (status = 'PENDING' AND available_at <= now()) OR (status = 'PROCESSING' AND locked_until < now())
    ORDER BY created_at, id
    FOR UPDATE SKIP LOCKED
    LIMIT 1
)
UPDATE resources_scan_jobs j
SET status = 'PROCESSING', attempts = attempts + 1,
    locked_until = now() + interval '10 minutes', updated_at = now()
FROM candidate c
WHERE j.id = c.id
RETURNING j.*;

-- name: GetResourceScanQueueStatus :one
SELECT
    COUNT(*) FILTER (WHERE status = 'PENDING')::bigint AS pending,
    COUNT(*) FILTER (WHERE status = 'PROCESSING')::bigint AS processing,
    COUNT(*) FILTER (WHERE status = 'DONE')::bigint AS done,
    COUNT(*) FILTER (WHERE status = 'FAILED')::bigint AS failed,
    COUNT(*) FILTER (WHERE status = 'FAILED' AND updated_at >= now() - interval '5 minutes')::bigint AS failed_recent
FROM resources_scan_jobs;

-- name: CompleteResourceScanJob :execrows
UPDATE resources_scan_jobs
SET status = 'DONE', locked_until = NULL, last_error = '', updated_at = now()
WHERE id = sqlc.arg('id')::uuid AND status = 'PROCESSING'
  AND attempts = sqlc.arg('attempts')::int;

-- name: RetryResourceScanJob :execrows
UPDATE resources_scan_jobs
SET status = CASE WHEN attempts < 3 THEN 'PENDING' ELSE 'FAILED' END,
    available_at = now() + CASE
        WHEN attempts <= 1 THEN interval '30 seconds'
        WHEN attempts = 2 THEN interval '2 minutes'
        ELSE interval '0 seconds'
    END,
    locked_until = NULL, last_error = sqlc.arg('last_error'), updated_at = now()
WHERE id = sqlc.arg('id')::uuid AND status = 'PROCESSING'
  AND attempts = sqlc.arg('attempts')::int;

-- name: FinishResourceScan :one
UPDATE resources_items
SET status = CASE WHEN sqlc.arg('clean')::boolean THEN 'READY_FOR_REVIEW' ELSE 'SCAN_FAILED' END,
    scan_status = CASE WHEN sqlc.arg('clean')::boolean THEN 'CLEAN' ELSE sqlc.arg('scan_status')::text END,
    scan_error = sqlc.arg('scan_error'), version = version + 1, updated_at = now()
WHERE id = sqlc.arg('resource_id')::uuid AND status = 'SCANNING'
  AND object_key = sqlc.arg('object_key')::text
RETURNING *;

-- name: UpdateResourceDraft :one
UPDATE products p
SET title = sqlc.arg('title'), description = sqlc.arg('description'),
    category = sqlc.arg('category'), cover_url = sqlc.arg('cover_url'), updated_at = now()
FROM resources_items ri
JOIN merchant_profiles mp ON mp.user_id = ri.merchant_id AND mp.status = 'APPROVED'
WHERE ri.product_id = p.id AND ri.id = sqlc.arg('resource_id')::uuid
  AND ri.merchant_id = sqlc.arg('merchant_id')::uuid
  AND p.merchant_id = ri.merchant_id AND p.delivery_type = 'DIGITAL'
  AND ri.status IN ('DRAFT', 'SCAN_FAILED', 'READY_FOR_REVIEW', 'REJECTED')
RETURNING p.*;

-- name: UpdateResourcePrice :one
UPDATE skus s
SET price_cents = sqlc.arg('price_cents')::bigint, updated_at = now()
FROM resources_items ri
JOIN merchant_profiles mp ON mp.user_id = ri.merchant_id AND mp.status = 'APPROVED'
JOIN products p ON p.id = ri.product_id AND p.merchant_id = ri.merchant_id AND p.delivery_type = 'DIGITAL'
WHERE ri.sku_id = s.id AND ri.id = sqlc.arg('resource_id')::uuid
  AND ri.merchant_id = sqlc.arg('merchant_id')::uuid
  AND ri.status IN ('DRAFT', 'SCAN_FAILED', 'READY_FOR_REVIEW', 'REJECTED')
RETURNING s.*;

-- name: SubmitResourceForReview :one
UPDATE resources_items
SET status = 'PENDING_REVIEW', reject_reason = '', version = version + 1, updated_at = now()
WHERE id = sqlc.arg('id')::uuid AND merchant_id = sqlc.arg('merchant_id')::uuid
  AND status = 'READY_FOR_REVIEW' AND scan_status = 'CLEAN'
  AND EXISTS (
      SELECT 1 FROM merchant_profiles mp
      WHERE mp.user_id = resources_items.merchant_id AND mp.status = 'APPROVED'
  )
RETURNING *;

-- name: SubmitDigitalProductForReview :one
UPDATE products p
SET status = 'PENDING_REVIEW', submitted_at = now(), updated_at = now()
FROM resources_items ri
JOIN merchant_profiles mp ON mp.user_id = ri.merchant_id AND mp.status = 'APPROVED'
WHERE ri.product_id = p.id AND ri.id = sqlc.arg('resource_id')::uuid
  AND ri.merchant_id = sqlc.arg('merchant_id')::uuid
  AND p.merchant_id = ri.merchant_id AND p.delivery_type = 'DIGITAL'
  AND p.status IN ('DRAFT', 'REJECTED') AND ri.status = 'PENDING_REVIEW'
RETURNING p.*;

-- name: WithdrawResourceForReview :one
UPDATE resources_items
SET status = 'READY_FOR_REVIEW', version = version + 1, updated_at = now()
WHERE id = sqlc.arg('id')::uuid AND merchant_id = sqlc.arg('merchant_id')::uuid
  AND status = 'PENDING_REVIEW'
  AND EXISTS (
      SELECT 1 FROM merchant_profiles mp
      WHERE mp.user_id = resources_items.merchant_id AND mp.status = 'APPROVED'
  )
RETURNING *;

-- name: WithdrawDigitalProductForReview :one
UPDATE products p
SET status = 'DRAFT', submitted_at = NULL, updated_at = now()
FROM resources_items ri
JOIN merchant_profiles mp ON mp.user_id = ri.merchant_id AND mp.status = 'APPROVED'
WHERE ri.product_id = p.id AND ri.id = sqlc.arg('resource_id')::uuid
  AND ri.merchant_id = sqlc.arg('merchant_id')::uuid AND p.merchant_id = ri.merchant_id
  AND p.status = 'PENDING_REVIEW'
RETURNING p.*;

-- name: ReviewResource :one
UPDATE resources_items
SET status = sqlc.arg('status')::text,
    reject_reason = CASE WHEN sqlc.arg('status')::text = 'REJECTED' THEN sqlc.arg('reject_reason') ELSE '' END,
    reviewed_by = sqlc.arg('reviewed_by')::uuid, reviewed_at = now(),
    version = version + 1, updated_at = now()
WHERE id = sqlc.arg('id')::uuid AND status = 'PENDING_REVIEW'
  AND version = sqlc.arg('version')::int
  AND scan_status = 'CLEAN'
  AND sqlc.arg('status')::text IN ('PUBLISHED', 'REJECTED')
RETURNING *;

-- name: ReviewDigitalProduct :one
UPDATE products p
SET status = sqlc.arg('status')::text,
    reject_reason = CASE WHEN sqlc.arg('status')::text = 'REJECTED' THEN sqlc.arg('reject_reason') ELSE '' END,
    reviewed_by = sqlc.arg('reviewed_by')::uuid, reviewed_at = now(), updated_at = now()
FROM resources_items ri
WHERE ri.product_id = p.id AND ri.id = sqlc.arg('resource_id')::uuid
  AND p.status = 'PENDING_REVIEW'
  AND sqlc.arg('status')::text IN ('ON_SALE', 'REJECTED')
RETURNING p.*;

-- name: SetResourceOffSale :one
UPDATE resources_items
SET status = 'OFF_SALE', version = version + 1, updated_at = now()
WHERE id = sqlc.arg('id')::uuid AND merchant_id = sqlc.arg('merchant_id')::uuid AND status = 'PUBLISHED'
  AND EXISTS (
      SELECT 1 FROM merchant_profiles mp
      WHERE mp.user_id = resources_items.merchant_id AND mp.status = 'APPROVED'
  )
RETURNING *;

-- name: SetDigitalProductOffSale :one
UPDATE products p
SET status = 'OFF_SALE', updated_at = now()
FROM resources_items ri
JOIN merchant_profiles mp ON mp.user_id = ri.merchant_id AND mp.status = 'APPROVED'
WHERE ri.product_id = p.id AND ri.id = sqlc.arg('resource_id')::uuid
  AND ri.merchant_id = sqlc.arg('merchant_id')::uuid AND p.merchant_id = ri.merchant_id
  AND p.status = 'ON_SALE'
RETURNING p.*;

-- name: SetResourceOnSale :one
UPDATE resources_items
SET status = 'PUBLISHED', version = version + 1, updated_at = now()
WHERE id = sqlc.arg('id')::uuid AND merchant_id = sqlc.arg('merchant_id')::uuid AND status = 'OFF_SALE'
  AND EXISTS (
      SELECT 1 FROM merchant_profiles mp
      WHERE mp.user_id = resources_items.merchant_id AND mp.status = 'APPROVED'
  )
RETURNING *;

-- name: SetDigitalProductOnSale :one
UPDATE products p
SET status = 'ON_SALE', updated_at = now()
FROM resources_items ri
JOIN merchant_profiles mp ON mp.user_id = ri.merchant_id AND mp.status = 'APPROVED'
WHERE ri.product_id = p.id AND ri.id = sqlc.arg('resource_id')::uuid
  AND ri.merchant_id = sqlc.arg('merchant_id')::uuid AND p.merchant_id = ri.merchant_id
  AND p.status = 'OFF_SALE'
RETURNING p.*;

-- name: IsPublishedResourceSKU :one
SELECT ri.id FROM resources_items ri
JOIN products p ON p.id = ri.product_id AND p.status = 'ON_SALE' AND p.delivery_type = 'DIGITAL'
JOIN merchant_profiles mp ON mp.user_id = ri.merchant_id AND mp.status = 'APPROVED'
WHERE ri.sku_id = sqlc.arg('sku_id')::uuid AND ri.status = 'PUBLISHED'
FOR SHARE OF ri, p, mp;

-- name: CreateFreeResourceEntitlement :exec
INSERT INTO resources_entitlements (resource_id, user_id)
SELECT ri.id, sqlc.arg('user_id')::uuid
FROM resources_items ri
JOIN products p ON p.id = ri.product_id AND p.status = 'ON_SALE'
JOIN merchant_profiles mp ON mp.user_id = ri.merchant_id AND mp.status = 'APPROVED'
WHERE ri.id = sqlc.arg('resource_id')::uuid AND ri.status = 'PUBLISHED'
ON CONFLICT (resource_id, user_id) DO UPDATE
SET revoked_at = NULL, granted_at = now(), order_id = NULL
WHERE resources_entitlements.revoked_at IS NOT NULL;

-- name: CreatePaidResourceEntitlementsForOrder :exec
INSERT INTO resources_entitlements (resource_id, user_id, order_id)
SELECT ri.id, o.user_id, o.id
FROM orders o
JOIN order_items oi ON oi.order_id = o.id
JOIN resources_items ri ON ri.sku_id = oi.sku_id AND ri.status IN ('PUBLISHED', 'OFF_SALE')
JOIN products p ON p.id = ri.product_id AND p.delivery_type = 'DIGITAL'
WHERE o.id = sqlc.arg('order_id')::uuid
ON CONFLICT (resource_id, user_id) DO UPDATE
SET order_id = EXCLUDED.order_id, granted_at = now(), revoked_at = NULL;

-- name: GetResourceEntitlement :one
SELECT * FROM resources_entitlements
WHERE resource_id = sqlc.arg('resource_id')::uuid AND user_id = sqlc.arg('user_id')::uuid;

-- name: ListUserResourceEntitlements :many
SELECT e.id AS entitlement_id, e.resource_id, e.order_id, e.granted_at, e.revoked_at,
       CASE WHEN mp.status = 'APPROVED' THEN ri.status ELSE 'OFF_SALE' END AS resource_status,
       ri.file_size_bytes, ri.original_filename,
       p.title, p.description, p.category, p.cover_url, s.price_cents
FROM resources_entitlements e
JOIN resources_items ri ON ri.id = e.resource_id
JOIN products p ON p.id = ri.product_id
JOIN skus s ON s.id = ri.sku_id
JOIN merchant_profiles mp ON mp.user_id = ri.merchant_id
WHERE e.user_id = sqlc.arg('user_id')::uuid
ORDER BY e.granted_at DESC, e.id DESC
LIMIT sqlc.arg('lim')::int OFFSET sqlc.arg('off')::int;

-- name: CountUserResourceEntitlements :one
SELECT COUNT(*)::bigint FROM resources_entitlements
WHERE user_id = sqlc.arg('user_id')::uuid;

-- name: CreateResourceDownloadTicket :exec
INSERT INTO resources_download_tickets (token_hash, resource_id, user_id, expires_at)
VALUES (sqlc.arg('token_hash')::bytea, sqlc.arg('resource_id')::uuid,
        sqlc.arg('user_id')::uuid, sqlc.arg('expires_at'));

-- name: ConsumeResourceDownloadTicket :one
UPDATE resources_download_tickets
SET consumed_at = now()
WHERE token_hash = sqlc.arg('token_hash')::bytea
  AND consumed_at IS NULL AND expires_at > now()
RETURNING resource_id, user_id;

-- name: GetResourceDownloadTicketOwner :one
SELECT resource_id, user_id
FROM resources_download_tickets
WHERE token_hash = sqlc.arg('token_hash')::bytea;

-- name: GetPublishedResourceFile :one
SELECT ri.id, ri.object_key, ri.original_filename, ri.content_type, ri.file_size_bytes,
       ri.sha256, p.title
FROM resources_items ri
JOIN products p ON p.id = ri.product_id AND p.status = 'ON_SALE'
JOIN merchant_profiles mp ON mp.user_id = ri.merchant_id AND mp.status = 'APPROVED'
WHERE ri.id = sqlc.arg('resource_id')::uuid AND ri.status = 'PUBLISHED';

-- name: RecordResourceDownloadAudit :exec
INSERT INTO resources_download_audit (resource_id, user_id, ticket_hash, action, outcome)
VALUES (sqlc.narg('resource_id')::uuid, sqlc.narg('user_id')::uuid,
        sqlc.narg('ticket_hash')::bytea, sqlc.arg('action'), sqlc.arg('outcome'))
ON CONFLICT (ticket_hash)
WHERE action = 'DOWNLOAD' AND outcome = 'DENIED' AND ticket_hash IS NOT NULL
DO NOTHING;
