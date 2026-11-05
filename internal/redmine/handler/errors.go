package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"

	"github.com/anton1ks96/mykct-api/internal/platform/httpapi"
	"github.com/anton1ks96/mykct-api/internal/redmine/domain"
	"github.com/gin-gonic/gin"
	"github.com/go-playground/validator/v10"
)

// Коды ошибок модуля Redmine.
const (
	// CodeNotLinked - привязки нет или ключ Redmine перестал действовать.
	CodeNotLinked = "REDMINE_NOT_LINKED"
	// CodeInvalidCredentials - пароль Redmine не подошёл или учётки нет.
	CodeInvalidCredentials = "REDMINE_INVALID_CREDENTIALS"
	// CodeForbidden - Redmine запретил действие.
	CodeForbidden = "REDMINE_FORBIDDEN"
	// CodeIssueNotFound - задачи нет или она не видна пользователю.
	CodeIssueNotFound = "REDMINE_ISSUE_NOT_FOUND"
	// CodeProjectNotFound - проекта нет или он не виден пользователю.
	CodeProjectNotFound = "REDMINE_PROJECT_NOT_FOUND"
	// CodeValidationFailed - Redmine отклонил данные.
	CodeValidationFailed = "REDMINE_VALIDATION_FAILED"
	// CodeUnavailable - Redmine не отвечает.
	CodeUnavailable = "REDMINE_UNAVAILABLE"
)

// mapDomainError переводит доменную ошибку в статус и тело ответа. Наружу
// уходят только тексты отсюда и тексты отказа самого Redmine (422).
func (h *Handler) mapDomainError(c *gin.Context, err error) (int, httpapi.APIError) {
	var validation *domain.ValidationError
	switch {
	case errors.Is(err, domain.ErrNotLinked):
		return http.StatusForbidden, httpapi.NewError(CodeNotLinked,
			"Redmine не подключён: войдите в приложение заново или подключите Redmine паролем")
	case errors.Is(err, domain.ErrInvalidCredentials):
		return http.StatusForbidden, httpapi.NewError(CodeInvalidCredentials,
			"Redmine не принял пароль: проверьте его или убедитесь, что у вас есть учётная запись в Redmine")
	case errors.Is(err, domain.ErrAccountMismatch):
		return http.StatusForbidden, httpapi.NewError(CodeForbidden,
			"Учётная запись Redmine принадлежит другому пользователю")
	case errors.Is(err, domain.ErrForbidden):
		return http.StatusForbidden, httpapi.NewError(CodeForbidden,
			"Redmine запретил это действие: не хватает прав или нужно сменить пароль в веб-версии Redmine")
	case errors.Is(err, domain.ErrIssueNotFound):
		return http.StatusNotFound, httpapi.NewErrorf(CodeIssueNotFound,
			"Задача #%s не найдена или недоступна", c.Param("id"))
	case errors.Is(err, domain.ErrProjectNotFound):
		return http.StatusNotFound, httpapi.NewErrorf(CodeProjectNotFound,
			"Проект %s не найден или недоступен", projectParam(c))
	case errors.As(err, &validation):
		return http.StatusUnprocessableEntity, httpapi.NewError(CodeValidationFailed,
			"Redmine не принял изменения: "+strings.Join(validation.Messages, "; "))
	case errors.Is(err, domain.ErrNothingToUpdate):
		return http.StatusBadRequest, httpapi.NewError(httpapi.CodeValidationError,
			"Нечего менять: укажите статус, описание, исполнителя или комментарий")
	case errors.Is(err, domain.ErrUnavailable) && writesIssue(c):
		return http.StatusServiceUnavailable, httpapi.NewError(CodeUnavailable,
			"Redmine не подтвердил сохранение: изменения могли сохраниться - обновите задачу, прежде чем повторять")
	case errors.Is(err, domain.ErrUnavailable):
		return http.StatusServiceUnavailable, httpapi.NewError(CodeUnavailable,
			"Redmine сейчас не отвечает, попробуйте позже")
	default:
		return http.StatusInternalServerError, httpapi.InternalError()
	}
}

// projectKey - ключ контекста gin с проектом создаваемой задачи, для текста ошибки.
const projectKey = "redmine.project_id"

// projectParam - проект из пути, из тела создания задачи или из фильтра списка.
func projectParam(c *gin.Context) string {
	if id := c.Param("id"); id != "" {
		return id
	}
	if id := c.GetString(projectKey); id != "" {
		return id
	}
	return c.Query("project_id")
}

// writesIssue - запрос создаёт или меняет задачу: Redmine мог успеть записать до сбоя.
func writesIssue(c *gin.Context) bool {
	return c.Request.Method != http.MethodGet && strings.Contains(c.FullPath(), "/redmine/issues")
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
	case "min", "gte":
		return "Не меньше " + fieldErr.Param()
	case "max", "lte":
		return "Не больше " + fieldErr.Param()
	case "oneof":
		return "Одно из: " + fieldErr.Param()
	default:
		return "Некорректное значение"
	}
}
