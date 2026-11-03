package domain

import "errors"

var (
	// ErrChatNotFound - чата нет или пользователь в нём не участник. Намеренно
	// неотличимо: о чужих чатах наружу не сообщаем.
	ErrChatNotFound = errors.New("chat not found")
	// ErrReadOnly - пользователь участник, но писать в чат не может.
	ErrReadOnly = errors.New("chat is read-only for user")
	// ErrNotAdmin - действие доступно только администратору.
	ErrNotAdmin = errors.New("action requires admin role")
	// ErrMessageNotFound - сообщения с таким номером в чате нет.
	ErrMessageNotFound = errors.New("message not found")
	// ErrEmptyMessage - в сообщении нет ни текста, ни вложений.
	ErrEmptyMessage = errors.New("message is empty")
	// ErrMessageTooLong - текст длиннее CHAT_MESSAGE_MAX_LENGTH.
	ErrMessageTooLong = errors.New("message is too long")
	// ErrInvalidContent - в тексте NUL: PostgreSQL такой текст не хранит.
	ErrInvalidContent = errors.New("message contains NUL")
	// ErrAttachmentTypeNotAllowed - расширение файла не из списка разрешённых.
	ErrAttachmentTypeNotAllowed = errors.New("attachment type is not allowed")
	// ErrAttachmentTooLarge - файл больше CHAT_MEDIA_MAX_FILE_MB.
	ErrAttachmentTooLarge = errors.New("attachment is too large")
	// ErrInvalidAttachment - имя, размер, превью или размеры кадра не годятся.
	ErrInvalidAttachment = errors.New("invalid attachment")
	// ErrQuotaExceeded - файл не влезает в квоту за сутки или неделю.
	ErrQuotaExceeded = errors.New("media quota exceeded")
	// ErrAttachmentNotUploaded - вложение не загружено, чужое, просрочено или
	// уже отправлено.
	ErrAttachmentNotUploaded = errors.New("attachment is not uploaded")
)
