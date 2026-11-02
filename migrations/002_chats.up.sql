CREATE TABLE chats (
    id              UUID        NOT NULL,
    kind            TEXT        NOT NULL,
    scope_key       TEXT        NOT NULL,
    title           TEXT        NOT NULL,
    write_policy    TEXT        NOT NULL,
    last_seq        BIGINT      NOT NULL DEFAULT 0,
    last_message_at TIMESTAMPTZ NULL,
    created_at      TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (id),
    CONSTRAINT uq_chats_scope_key UNIQUE (scope_key)
);

COMMENT ON TABLE chats IS 'Чаты; стандартные заводятся сами по снимку групп из LDAP';
COMMENT ON COLUMN chats.scope_key IS 'Область чата: group:ИТ25-11, course:ИТ25, profile:ИТ24:BE, english:2026:ИТ25:B1.21';
COMMENT ON COLUMN chats.title IS 'Название; у курсового - код набора, номер курса считается при выдаче';
COMMENT ON COLUMN chats.write_policy IS 'Кто пишет: members - участники, admins - только администраторы';
COMMENT ON COLUMN chats.last_seq IS 'Номер последнего сообщения; растёт под блокировкой строки, без дыр';

CREATE TABLE chat_members (
    chat_id       UUID        NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
    user_id       TEXT        NOT NULL,
    user_name     TEXT        NOT NULL,
    user_role     TEXT        NOT NULL,
    last_read_seq BIGINT      NOT NULL DEFAULT 0,
    joined_at     TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (chat_id, user_id)
);

COMMENT ON TABLE chat_members IS 'Участники чатов; состав стандартных чатов ведёт синхронизация из снимка LDAP';
COMMENT ON COLUMN chat_members.user_name IS 'ФИО из снимка, обновляется синхронизацией';
COMMENT ON COLUMN chat_members.last_read_seq IS 'До какого сообщения прочитано; новому участнику - последнее на момент вступления';

CREATE INDEX idx_chat_members_user ON chat_members (user_id);

CREATE TABLE chat_member_syncs (
    user_id    TEXT        NOT NULL,
    groups_at  TIMESTAMPTZ NOT NULL,
    scope_hash TEXT        NOT NULL,
    synced_at  TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (user_id)
);

COMMENT ON TABLE chat_member_syncs IS 'Последний применённый снимок групп пользователя: строка - замок синхронизации, снимок старее не применяется';
COMMENT ON COLUMN chat_member_syncs.groups_at IS 'Время снимка групп (вход); у токенов без времени - начало эпохи';
COMMENT ON COLUMN chat_member_syncs.scope_hash IS 'Отпечаток набора чатов, имени и роли: тот же снимок с другим набором применяется заново';

CREATE TABLE chat_messages (
    chat_id     UUID        NOT NULL REFERENCES chats (id) ON DELETE CASCADE,
    seq         BIGINT      NOT NULL,
    client_id   UUID        NOT NULL,
    sender_id   TEXT        NOT NULL,
    sender_name TEXT        NOT NULL,
    content     TEXT        NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL,
    deleted_at  TIMESTAMPTZ NULL,
    deleted_by  TEXT        NULL,
    PRIMARY KEY (chat_id, seq),
    CONSTRAINT uq_chat_messages_client UNIQUE (chat_id, sender_id, client_id)
);

COMMENT ON TABLE chat_messages IS 'Сообщения; seq идёт по чату без дыр и в порядке коммита';
COMMENT ON COLUMN chat_messages.client_id IS 'Ключ идемпотентности от клиента: повтор отправки не создаёт дубль';
COMMENT ON COLUMN chat_messages.sender_name IS 'ФИО отправителя на момент отправки';
COMMENT ON COLUMN chat_messages.deleted_at IS 'Удалено администратором; текст остаётся для разбора жалоб, наружу уходит надгробие';
