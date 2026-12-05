CREATE TABLE slack_users (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    slack_user_id VARCHAR(255) NOT NULL,
    display_name VARCHAR(255) NULL,
    real_name VARCHAR(255) NULL,
    first_used_at TIMESTAMP NULL,
    last_used_at TIMESTAMP NULL,
    created_at TIMESTAMP NULL,
    updated_at TIMESTAMP NULL,
    UNIQUE KEY slack_users_slack_user_id_unique (slack_user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
