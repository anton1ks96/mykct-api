package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/anton1ks96/mykct-api/internal/platform/httpapi"
	"github.com/gin-gonic/gin"
	"github.com/go-playground/validator/v10"
)

// Коды ошибок модуля чатов.
const (
	// CodeChatNotFound - чата нет или пользователь в нём не участник.
	CodeChatNotFound = "CHAT_NOT_FOUND"
	// CodeChatReadOnly - писать в чат могут только администраторы и преподаватели.
	CodeChatReadOnly = "CHAT_READ_ONLY"
	// CodeMessageNotFound - сообщения с таким номером в чате нет.
	CodeMessageNotFound = "MESSAGE_NOT_FOUND"
	// CodeAttachmentTypeNotAllowed - расширение файла не из списка разрешённых.
	CodeAttachmentTypeNotAllowed = "ATTACHMENT_TYPE_NOT_ALLOWED"
	// CodeAttachmentTooLarge - файл больше предела.
	CodeAttachmentTooLarge = "ATTACHMENT_TOO_LARGE"
	// CodeMediaQuotaExceeded - квота загрузок за сутки или неделю исчерпана.
	CodeMediaQuotaExceeded = "MEDIA_QUOTA_EXCEEDED"
	// CodeAttachmentNotUploaded - файл не загружен, чужой, просрочен или уже отправлен.
	CodeAttachmentNotUploaded = "ATTACHMENT_NOT_UPLOADED"
)

// attachmentFieldReasons - почему не годится поле заявки на вложение.
var attachmentFieldReasons = map[string]string{
	"name":           "До 255 символов, без / и \\, управляющих символов и смены направления текста",
	"size":           "Больше нуля",
	"thumb":          "JPEG не больше 4 КБ",
	"width":          "От 0 до 20000",
	"height":         "От 0 до 20000",
	"duration_ms":    "От 0 до 86400000",
	"attachment_ids": "Не больше 10 файлов",
}

// mapDomainError переводит доменную ошибку в статус и тело ответа. Наружу
// уходит только описанный здесь текст: содержимое err не показываем. Чат и
// сообщение называются так, как их передали в пути запроса.
func (h *Handler) mapDomainError(c *gin.Context, err error) (int, httpapi.APIError) {
	var (
		fieldErr    *domain.AttachmentFieldError
		notUploaded *domain.NotUploadedError
	)
	switch {
	case errors.Is(err, domain.ErrChatNotFound):
		return http.StatusNotFound, httpapi.NewErrorf(CodeChatNotFound,
			"Чат %s не найден или вы в нём не состоите", c.Param("id"))
	case errors.Is(err, domain.ErrReadOnly):
		return http.StatusForbidden, httpapi.NewError(CodeChatReadOnly,
			"В этом чате пишут только администраторы и преподаватели")
	case errors.Is(err, domain.ErrNotAdmin):
		return http.StatusForbidden, httpapi.NewError(httpapi.CodeForbidden,
			"Удалять сообщения может только администратор")
	case errors.Is(err, domain.ErrMessageNotFound):
		return http.StatusNotFound, httpapi.NewErrorf(CodeMessageNotFound,
			"Сообщение %s в чате не найдено", c.Param("seq"))
	case errors.Is(err, domain.ErrEmptyMessage):
		return http.StatusBadRequest, fieldError("content", "Сообщение пустое")
	case errors.Is(err, domain.ErrMessageTooLong):
		return http.StatusBadRequest, fieldError("content",
			fmt.Sprintf("Не длиннее %d символов", h.messageMaxLength))
	case errors.Is(err, domain.ErrInvalidContent):
		return http.StatusBadRequest, fieldError("content", "Символ NUL недопустим")
	case errors.Is(err, domain.ErrAttachmentTypeNotAllowed):
		return http.StatusUnsupportedMediaType, httpapi.NewError(CodeAttachmentTypeNotAllowed,
			"Такие файлы отправлять нельзя: можно фото, видео, pdf, документы Office, txt и zip")
	case errors.Is(err, domain.ErrAttachmentTooLarge):
		return http.StatusRequestEntityTooLarge, httpapi.NewErrorf(CodeAttachmentTooLarge,
			"Файл больше %d МБ", h.maxFileBytes>>20)
	case errors.Is(err, domain.ErrQuotaExceeded):
		return http.StatusForbidden, quotaError(err)
	case errors.As(err, &notUploaded):
		ids := make([]string, 0, len(notUploaded.IDs))
		for _, id := range notUploaded.IDs {
			ids = append(ids, id.String())
		}
		return http.StatusConflict, httpapi.NewErrorf(CodeAttachmentNotUploaded,
			"Не загрузились или устарели файлы: %d, прикрепите их заново", len(ids)).
			WithDetails(map[string]string{"attachment_ids": strings.Join(ids, ",")})
	case errors.Is(err, domain.ErrAttachmentNotUploaded):
		return http.StatusConflict, httpapi.NewError(CodeAttachmentNotUploaded,
			"Файл не загрузился или устарел, прикрепите его заново")
	case errors.As(err, &fieldErr):
		return http.StatusBadRequest, fieldError(fieldErr.Field, attachmentFieldReasons[fieldErr.Field])
	case errors.Is(err, domain.ErrInvalidAttachment):
		return http.StatusBadRequest, httpapi.NewError(httpapi.CodeValidationError,
			"Проверьте вложения: имя файла, размер, превью и не больше 10 файлов в сообщении")
	default:
		return http.StatusInternalServerError, httpapi.InternalError()
	}
}

// quotaError - сколько из квоты осталось, в окне, которое не пустило файл.
func quotaError(err error) httpapi.APIError {
	var quota *domain.QuotaError
	if !errors.As(err, &quota) {
		return httpapi.NewError(CodeMediaQuotaExceeded, "Лимит загрузки файлов исчерпан, попробуйте позже")
	}

	window := "сутки"
	if quota.Window == domain.QuotaWeek {
		window = "неделю"
	}
	left := max(quota.Limit-quota.Used, 0)

	return httpapi.NewErrorf(CodeMediaQuotaExceeded, "Лимит файлов на %s - %d МБ, осталось %d МБ",
		window, quota.Limit>>20, left>>20)
}

// abortWithDomainError отвечает ошибкой, разобранной по доменному типу.
func (h *Handler) abortWithDomainError(c *gin.Context, err error) {
	c.AbortWithStatusJSON(h.mapDomainError(c, err))
}

// fieldError - ошибка валидации одного поля.
func fieldError(field, reason string) httpapi.APIError {
	return httpapi.NewError(httpapi.CodeValidationError, "Проверьте правильность заполнения полей").
		WithDetails(map[string]string{field: reason})
}

// abortWithFieldError отвечает ошибкой валидации одного поля.
func abortWithFieldError(c *gin.Context, field, reason string) {
	c.AbortWithStatusJSON(http.StatusBadRequest, fieldError(field, reason))
}

// abortWithValidationError отвечает разбором ошибок валидации по полям. Имена
// полей - как их видит клиент, из тегов json и form запроса req.
func abortWithValidationError(c *gin.Context, req any, err error) {
	apiErr := httpapi.NewError(httpapi.CodeValidationError, "Проверьте правильность заполнения полей")

	var validationErrs validator.ValidationErrors
	var maxBytesErr *http.MaxBytesError
	var typeErr *json.UnmarshalTypeError
	switch {
	case errors.As(err, &validationErrs):
		details := make(map[string]string, len(validationErrs))
		for _, fieldErr := range validationErrs {
			details[fieldName(req, fieldErr)] = validationMessage(fieldErr)
		}
		apiErr = apiErr.WithDetails(details)
	case errors.As(err, &maxBytesErr):
		apiErr = httpapi.NewError(httpapi.CodeValidationError, "Слишком большой запрос")
	case errors.As(err, &typeErr) && typeErr.Field != "":
		apiErr = apiErr.WithDetails(map[string]string{typeErr.Field: "Неверный тип значения"})
	}

	c.AbortWithStatusJSON(http.StatusBadRequest, apiErr)
}

// fieldName - имя поля из тега json или form; без тега - имя поля структуры.
func fieldName(req any, fieldErr validator.FieldError) string {
	t := reflect.TypeOf(req)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	if field, ok := t.FieldByName(fieldErr.StructField()); ok {
		for _, key := range []string{"json", "form"} {
			if name, _, _ := strings.Cut(field.Tag.Get(key), ","); name != "" && name != "-" {
				return name
			}
		}
	}

	return strings.ToLower(fieldErr.Field())
}

// validationMessage - причина отказа по конкретному полю, на русском.
func validationMessage(fieldErr validator.FieldError) string {
	switch fieldErr.Tag() {
	case "required":
		return "Поле обязательно"
	case "uuid":
		return "Ожидается UUID"
	case "min":
		return "Не меньше " + fieldErr.Param()
	case "max":
		return "Не больше " + fieldErr.Param()
	default:
		return "Некорректное значение"
	}
}
