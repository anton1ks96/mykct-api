CREATE TABLE redmine_accounts (
    user_id         TEXT        NOT NULL,
    redmine_user_id BIGINT      NOT NULL,
    redmine_name    TEXT        NOT NULL,
    api_key         BYTEA       NOT NULL,
    state           TEXT        NOT NULL,
    poll_cursor     TIMESTAMPTZ NOT NULL,
    verified_at     TIMESTAMPTZ NOT NULL,
    due_checked_on  DATE        NULL,
    linked_at       TIMESTAMPTZ NOT NULL,
    expires_at      TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (user_id),
    CONSTRAINT chk_redmine_accounts_state CHECK (state IN ('active', 'invalid'))
);

COMMENT ON TABLE redmine_accounts IS 'Привязки пользователей приложения к Redmine колледжа';
COMMENT ON COLUMN redmine_accounts.user_id IS 'Логин приложения; в Redmine тот же логин';
COMMENT ON COLUMN redmine_accounts.api_key IS 'Ключ API Redmine: AES-256-GCM (pkg/sealbox), логин - associated data';
COMMENT ON COLUMN redmine_accounts.state IS 'active - ключ рабочий; invalid - Redmine ответил 401, нужна новая привязка';
COMMENT ON COLUMN redmine_accounts.poll_cursor IS 'С какого updated_on (часы Redmine) читать изменения для push';
COMMENT ON COLUMN redmine_accounts.verified_at IS 'Когда ключ последний раз проверен через /users/current.json';
COMMENT ON COLUMN redmine_accounts.due_checked_on IS 'День колледжа, за который уже собраны напоминания о сроке';
COMMENT ON COLUMN redmine_accounts.expires_at IS 'Срок привязки; продлевают вход, проверка ключа и обращения';

CREATE INDEX idx_redmine_accounts_expires ON redmine_accounts (expires_at);
