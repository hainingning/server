CREATE TABLE payment_reconciliation (
    order_id BIGINT PRIMARY KEY,
    state VARCHAR(24) NOT NULL DEFAULT '',
    attempts INT NOT NULL DEFAULT 0,
    retry_at BIGINT NOT NULL DEFAULT 0,
    updated_at BIGINT NOT NULL DEFAULT 0,
    evidence VARCHAR(128) NOT NULL DEFAULT ''
);

-- A pre-snapshot V1 order may already have a live payment URL.
INSERT INTO payment_reconciliation (order_id, state)
SELECT id, 'legacy' FROM `order`
WHERE method = 'EPay' AND status = 1 AND payment_currency = '';
