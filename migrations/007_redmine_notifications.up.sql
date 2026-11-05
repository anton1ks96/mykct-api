CREATE TABLE redmine_notifications (
    user_id     TEXT        NOT NULL REFERENCES redmine_accounts (user_id) ON DELETE CASCADE,
    event_key   TEXT        NOT NULL,
    kind        TEXT        NOT NULL,
    issue_id    BIGINT      NOT NULL,
    journal_id  BIGINT      NULL,
    title       TEXT        NOT NULL,
    body        TEXT        NOT NULL,
    occurred_at TIMESTAMPTZ NOT NULL,
    send_at     TIMESTAMPTZ NOT NULL,
    sent_at     TIMESTAMPTZ NULL,
    expires_at  TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (user_id, event_key)
);

COMMENT ON TABLE redmine_notifications IS 'Очередь push об изменениях задач Redmine; ключ события не даёт дублей при повторном разборе окна';
COMMENT ON COLUMN redmine_notifications.event_key IS 'a:j:<журнал> и a:c:<задача> - назначили на меня, j:<журнал> - изменение другим, c:<журнал> - напоминание о комментарии, d:<задача>:<дата> - срок сегодня';
COMMENT ON COLUMN redmine_notifications.occurred_at IS 'Когда случилось в Redmine; старше 12 часов не рассылается';
COMMENT ON COLUMN redmine_notifications.send_at IS 'Когда разослать: напоминание о комментарии - с задержкой';
COMMENT ON COLUMN redmine_notifications.sent_at IS 'Захват перед отправкой: строку отправляет тот, кто её отметил';

CREATE INDEX idx_redmine_notifications_pending ON redmine_notifications (send_at) WHERE sent_at IS NULL;
CREATE INDEX idx_redmine_notifications_expires ON redmine_notifications (expires_at);
