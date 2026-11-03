ALTER TABLE refresh_sessions ADD COLUMN groups_at TIMESTAMPTZ NULL;

-- До колонки снимок групп считался сделанным при создании сессии
UPDATE refresh_sessions SET groups_at = created_at;

COMMENT ON COLUMN refresh_sessions.groups_at IS 'Когда прочитаны группы снимка; NULL - при входе не прочитались, и снимок не новее прежнего';
