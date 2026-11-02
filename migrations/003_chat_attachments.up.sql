CREATE TABLE chat_attachments (
    id          UUID        NOT NULL,
    chat_id     UUID        NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
    uploader_id TEXT        NOT NULL,
    kind        TEXT        NOT NULL,
    mime        TEXT        NOT NULL,
    name        TEXT        NOT NULL,
    size        BIGINT      NOT NULL,
    width       INTEGER     NOT NULL DEFAULT 0,
    height      INTEGER     NOT NULL DEFAULT 0,
    duration_ms INTEGER     NOT NULL DEFAULT 0,
    thumb       BYTEA       NULL,
    storage_key TEXT        NOT NULL,
    status      TEXT        NOT NULL,
    message_seq BIGINT      NULL,
    position    SMALLINT    NOT NULL DEFAULT 0,
    created_at  TIMESTAMPTZ NOT NULL,
    expires_at  TIMESTAMPTZ NULL,
    PRIMARY KEY (id),
    FOREIGN KEY (chat_id, message_seq) REFERENCES chat_messages (chat_id, seq) ON DELETE CASCADE
);

COMMENT ON TABLE chat_attachments IS 'Файлы сообщений; сам файл лежит в S3 под storage_key';
COMMENT ON COLUMN chat_attachments.size IS 'Размер, заявленный при создании: он же в квоте и в политике загрузки';
COMMENT ON COLUMN chat_attachments.thumb IS 'Маленькое превью от клиента, чтобы пузырь рисовался до загрузки файла';
COMMENT ON COLUMN chat_attachments.storage_key IS 'Ключ в S3: upload/... до отправки, chat/... после копии в постоянный';
COMMENT ON COLUMN chat_attachments.status IS 'pending - ссылка на загрузку выдана; ready - файл проверен и скопирован';
COMMENT ON COLUMN chat_attachments.message_seq IS 'К какому сообщению прикреплено; NULL - ещё не отправлено';
COMMENT ON COLUMN chat_attachments.expires_at IS 'До какого момента ждём отправки; у прикреплённых NULL';

CREATE INDEX idx_chat_attachments_message ON chat_attachments (chat_id, message_seq)
    WHERE message_seq IS NOT NULL;
CREATE INDEX idx_chat_attachments_quota ON chat_attachments (uploader_id, created_at);
CREATE INDEX idx_chat_attachments_expires ON chat_attachments (expires_at)
    WHERE message_seq IS NULL;
