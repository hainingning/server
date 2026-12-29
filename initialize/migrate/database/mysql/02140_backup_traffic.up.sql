CREATE TABLE subscribe_backup_rule (
    plan_id BIGINT PRIMARY KEY,
    enabled BOOLEAN NOT NULL DEFAULT FALSE,
    server_id BIGINT NOT NULL,
    node_ids TEXT NOT NULL,
    retired_ids TEXT NOT NULL,
    label VARCHAR(48) NOT NULL,
    limit_bytes BIGINT NOT NULL,
    version BIGINT NOT NULL
);

CREATE TABLE user_subscribe_backup (
    user_subscribe_id BIGINT PRIMARY KEY,
    cycle_no BIGINT NOT NULL DEFAULT 1,
    upload BIGINT NOT NULL DEFAULT 0,
    download BIGINT NOT NULL DEFAULT 0,
    reset_day VARCHAR(10) NOT NULL DEFAULT ''
);

CREATE TABLE subscription_reset_receipt (
    user_subscribe_id BIGINT NOT NULL,
    operation_id VARCHAR(80) NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (user_subscribe_id, operation_id)
);

CREATE TABLE traffic_flush_receipt (
    batch_id VARCHAR(36) PRIMARY KEY,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);

ALTER TABLE traffic_log ADD COLUMN is_backup BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE traffic_log ADD COLUMN cycle_no BIGINT;
