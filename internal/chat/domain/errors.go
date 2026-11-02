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
)
