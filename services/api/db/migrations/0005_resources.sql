-- +goose Up

ALTER TABLE products
    ADD COLUMN delivery_type text NOT NULL DEFAULT 'PHYSICAL',
    ADD CONSTRAINT products_delivery_type_check CHECK (delivery_type IN ('PHYSICAL', 'DIGITAL'));

-- The composite unique key lets a resource prove that its SKU belongs to its product.
ALTER TABLE skus ADD CONSTRAINT skus_id_product_id_unique UNIQUE (id, product_id);

CREATE TABLE resources_items (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    merchant_id       uuid NOT NULL REFERENCES users (id),
    product_id        uuid NOT NULL UNIQUE REFERENCES products (id) ON DELETE RESTRICT,
    sku_id            uuid NOT NULL UNIQUE,
    status            text NOT NULL DEFAULT 'DRAFT',
    object_key        text UNIQUE,
    original_filename text NOT NULL DEFAULT '',
    content_type      text NOT NULL DEFAULT 'application/octet-stream',
    file_size_bytes   bigint NOT NULL DEFAULT 0,
    sha256            text NOT NULL DEFAULT '',
    scan_status       text NOT NULL DEFAULT 'PENDING',
    scan_error        text NOT NULL DEFAULT '',
    reject_reason     text NOT NULL DEFAULT '',
    reviewed_by       uuid REFERENCES users (id),
    reviewed_at       timestamptz,
    version           integer NOT NULL DEFAULT 1,
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT resources_items_status_check CHECK (status IN (
        'DRAFT', 'SCANNING', 'SCAN_FAILED', 'READY_FOR_REVIEW',
        'PENDING_REVIEW', 'REJECTED', 'PUBLISHED', 'OFF_SALE'
    )),
    CONSTRAINT resources_items_scan_status_check CHECK (scan_status IN (
        'PENDING', 'CLEAN', 'INFECTED', 'ERROR'
    )),
    CONSTRAINT resources_items_file_size_check CHECK (file_size_bytes >= 0),
    CONSTRAINT resources_items_version_check CHECK (version > 0),
    CONSTRAINT resources_items_sku_product_fk FOREIGN KEY (sku_id, product_id)
        REFERENCES skus (id, product_id) ON DELETE RESTRICT
);

CREATE INDEX resources_items_public_idx
    ON resources_items (created_at DESC, id DESC)
    WHERE status = 'PUBLISHED';
CREATE INDEX resources_items_merchant_idx
    ON resources_items (merchant_id, updated_at DESC, id DESC);
CREATE INDEX resources_items_review_idx
    ON resources_items (updated_at, id)
    WHERE status = 'PENDING_REVIEW';

CREATE TABLE resources_scan_jobs (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    resource_id uuid NOT NULL REFERENCES resources_items (id) ON DELETE CASCADE,
    object_key  text NOT NULL,
    status      text NOT NULL DEFAULT 'PENDING',
    attempts    integer NOT NULL DEFAULT 0,
    available_at timestamptz NOT NULL DEFAULT now(),
    locked_until timestamptz,
    last_error  text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT resources_scan_jobs_status_check CHECK (status IN ('PENDING', 'PROCESSING', 'DONE', 'FAILED')),
    CONSTRAINT resources_scan_jobs_attempts_check CHECK (attempts >= 0)
);
CREATE INDEX resources_scan_jobs_claim_idx
    ON resources_scan_jobs (status, available_at, created_at, id);

CREATE TABLE resources_entitlements (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    resource_id uuid NOT NULL REFERENCES resources_items (id) ON DELETE RESTRICT,
    user_id     uuid NOT NULL REFERENCES users (id),
    order_id    uuid REFERENCES orders (id),
    granted_at  timestamptz NOT NULL DEFAULT now(),
    revoked_at  timestamptz,
    CONSTRAINT resources_entitlements_resource_user_unique UNIQUE (resource_id, user_id)
);
CREATE INDEX resources_entitlements_user_idx
    ON resources_entitlements (user_id, granted_at DESC, id DESC);
CREATE INDEX resources_entitlements_order_idx
    ON resources_entitlements (order_id) WHERE order_id IS NOT NULL;

CREATE TABLE resources_download_tickets (
    token_hash  bytea PRIMARY KEY,
    resource_id uuid NOT NULL REFERENCES resources_items (id) ON DELETE RESTRICT,
    user_id     uuid NOT NULL REFERENCES users (id),
    expires_at  timestamptz NOT NULL,
    consumed_at timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX resources_download_tickets_expiry_idx
    ON resources_download_tickets (expires_at) WHERE consumed_at IS NULL;

CREATE TABLE resources_download_audit (
    id          bigserial PRIMARY KEY,
    resource_id uuid REFERENCES resources_items (id) ON DELETE SET NULL,
    user_id     uuid REFERENCES users (id) ON DELETE SET NULL,
    ticket_hash bytea,
    action      text NOT NULL,
    outcome     text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT resources_download_audit_action_check CHECK (action IN ('TICKET_ISSUED', 'DOWNLOAD')),
    CONSTRAINT resources_download_audit_outcome_check CHECK (outcome IN ('OK', 'DENIED', 'FAILED'))
);
CREATE INDEX resources_download_audit_resource_idx
    ON resources_download_audit (resource_id, created_at DESC);
-- Keep one durable rejection record for a known one-use ticket; replaying that
-- bearer value must not turn an authenticated audit fact into unbounded writes.
CREATE UNIQUE INDEX resources_download_audit_ticket_denied_unique
    ON resources_download_audit (ticket_hash)
    WHERE action = 'DOWNLOAD' AND outcome = 'DENIED' AND ticket_hash IS NOT NULL;

-- Any future refund path that transitions an order to REFUNDED must revoke its
-- digital-download rights in the same transaction, regardless of which provider
-- or administrative flow performed the transition.
--
-- goose 自带 SQL 切分器按分号切语句，函数体里的分号必须用 StatementBegin/End
-- 包起来，否则会在 `$$` 处被截断（实测报 unterminated dollar-quoted string）。
-- +goose StatementBegin
CREATE FUNCTION resources_revoke_entitlements_after_refund() RETURNS trigger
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
-- +goose StatementBegin
CREATE TRIGGER resources_order_refund_revoke
    AFTER UPDATE OF status ON orders
    FOR EACH ROW EXECUTE FUNCTION resources_revoke_entitlements_after_refund();
-- +goose StatementEnd

INSERT INTO modules (key, capability, name, description, version, status, rollout_pct, depends_on)
VALUES ('resources', 'ext:digital_resources', '数字资源', '商户供给、平台审核的数字资源库', '1.0.0', 'DISABLED', 0, '{}');

-- +goose Down

DROP TRIGGER resources_order_refund_revoke ON orders;
DROP FUNCTION resources_revoke_entitlements_after_refund();
DELETE FROM modules WHERE key = 'resources';
DROP TABLE resources_download_audit;
DROP TABLE resources_download_tickets;
DROP TABLE resources_entitlements;
DROP TABLE resources_scan_jobs;
DROP TABLE resources_items;
ALTER TABLE skus DROP CONSTRAINT skus_id_product_id_unique;
ALTER TABLE products DROP CONSTRAINT products_delivery_type_check;
ALTER TABLE products DROP COLUMN delivery_type;
