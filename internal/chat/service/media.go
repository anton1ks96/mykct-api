package service

import (
	"bytes"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/anton1ks96/mykct-api/internal/chat/domain"
	"github.com/google/uuid"
)

// Пределы заявки на вложение.
const (
	maxNameLength  = 255
	maxThumbBytes  = 4 << 10
	maxDimension   = 20000
	maxDurationMS  = 24 * 60 * 60 * 1000
	maxAttachments = 10
)

// mediaType - что известно о разрешённом расширении.
type mediaType struct {
	mime string
	kind string
}

// allowedTypes - разрешённые расширения. MIME берётся отсюда, а не от клиента:
// он попадает и в политику загрузки, и в ответ хранилища при скачивании. SVG и
// HTML нет - браузер выполнил бы скрипт из них.
var allowedTypes = map[string]mediaType{
	"jpg":  {"image/jpeg", domain.AttachmentImage},
	"jpeg": {"image/jpeg", domain.AttachmentImage},
	"png":  {"image/png", domain.AttachmentImage},
	"heic": {"image/heic", domain.AttachmentImage},
	"webp": {"image/webp", domain.AttachmentImage},
	"gif":  {"image/gif", domain.AttachmentImage},
	"mp4":  {"video/mp4", domain.AttachmentVideo},
	"mov":  {"video/quicktime", domain.AttachmentVideo},
	"pdf":  {"application/pdf", domain.AttachmentFile},
	"doc":  {"application/msword", domain.AttachmentFile},
	"docx": {"application/vnd.openxmlformats-officedocument.wordprocessingml.document", domain.AttachmentFile},
	"xls":  {"application/vnd.ms-excel", domain.AttachmentFile},
	"xlsx": {"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", domain.AttachmentFile},
	"ppt":  {"application/vnd.ms-powerpoint", domain.AttachmentFile},
	"pptx": {"application/vnd.openxmlformats-officedocument.presentationml.presentation", domain.AttachmentFile},
	"txt":  {"text/plain", domain.AttachmentFile},
	"zip":  {"application/zip", domain.AttachmentFile},
}

// mediaTypeOf находит тип по расширению имени файла.
func mediaTypeOf(name string) (mediaType, bool) {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	media, ok := allowedTypes[ext]
	return media, ok
}

// invalidField - первое негодное поле заявки на вложение, как оно называется в
// API; пусто - заявка годится.
func invalidField(name string, in *CreateAttachmentInput) string {
	switch {
	case !validName(name):
		return "name"
	case in.Size < 1:
		return "size"
	case !validThumb(in.Thumb):
		return "thumb"
	case in.Width < 0 || in.Width > maxDimension:
		return "width"
	case in.Height < 0 || in.Height > maxDimension:
		return "height"
	case in.DurationMS < 0 || in.DurationMS > maxDurationMS:
		return "duration_ms"
	}
	return ""
}

// validName - имя для показа и Content-Disposition: без путей, управляющих
// символов и смены направления текста (ими подделывают расширение), не
// длиннее 255 символов.
func validName(name string) bool {
	if name == "" || utf8.RuneCountInString(name) > maxNameLength || !utf8.ValidString(name) {
		return false
	}
	return !strings.ContainsFunc(name, func(r rune) bool {
		return r == '/' || r == '\\' || unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r)
	})
}

// validThumb - превью необязательно, а если есть - JPEG до 4 КБ: его декодируют
// у всех участников без тапа, поэтому другие форматы не пускаем.
func validThumb(thumb []byte) bool {
	return len(thumb) == 0 || len(thumb) <= maxThumbBytes && bytes.HasPrefix(thumb, []byte{0xFF, 0xD8, 0xFF})
}

// UploadPrefix - префикс загрузочных ключей. После отправки или брошенной
// заявки объекты под ним не нужны, и бакет удаляет их сам через сутки.
const UploadPrefix = "upload/"

// uploadKey - ключ, под который клиент загружает файл. Имени файла в ключе нет:
// его не надо ни экранировать, ни проверять.
func uploadKey(chatID, id uuid.UUID) string {
	return UploadPrefix + chatID.String() + "/" + id.String()
}

// fileKey - постоянный ключ файла после отправки сообщения.
func fileKey(chatID, id uuid.UUID) string {
	return "chat/" + chatID.String() + "/" + id.String()
}

// deletedKey - ключ файла удалённого сообщения: выданные на chat/... ссылки по
// нему уже не работают.
func deletedKey(chatID, id uuid.UUID) string {
	return "deleted/" + chatID.String() + "/" + id.String()
}

// contentDisposition - как хранилище отдаёт файл: фото и видео показываются,
// документы скачиваются. Имя - по RFC 6266 с запасным ASCII-вариантом.
func contentDisposition(att *domain.Attachment) string {
	mode := "attachment"
	if att.Kind == domain.AttachmentImage || att.Kind == domain.AttachmentVideo {
		mode = "inline"
	}

	return mode + `; filename="` + asciiName(att.Name) + `"; filename*=UTF-8''` + encodeRFC5987(att.Name)
}

// asciiName - имя для старых клиентов: всё, что не печатный ASCII, и кавычки -
// подчёркивания.
func asciiName(name string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e || r == '"' || r == '\\' {
			return '_'
		}
		return r
	}, name)
}

// encodeRFC5987 кодирует имя для filename*: разрешённые символы как есть,
// остальные байты UTF-8 - процентами.
func encodeRFC5987(name string) string {
	const hex = "0123456789ABCDEF"

	var b strings.Builder
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c < 0x80 && (unicode.IsLetter(rune(c)) || unicode.IsDigit(rune(c)) ||
			strings.IndexByte("!#$&+-.^_`|~", c) >= 0) {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&0x0f])
	}

	return b.String()
}
