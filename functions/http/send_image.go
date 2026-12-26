package function

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

// imageInput is a validated outbound photo: either a URL Telegram fetches or
// raw bytes uploaded via multipart/form-data.
type imageInput struct {
	url      string
	mime     string
	filename string
	data     []byte
}

func (i *imageInput) isURL() bool {
	return i.url != ""
}

var allowedImageMIME = map[string]string{
	"image/jpeg": ".jpg",
	"image/png":  ".png",
	"image/webp": ".webp",
	"image/gif":  ".gif",
}

func parseImageInput(raw string) (*imageInput, error) {
	if raw == "" {
		return nil, errors.New("image is empty")
	}
	if strings.HasPrefix(strings.ToLower(raw), "data:") {
		return parseImageDataURL(raw)
	}

	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("image must be an http(s) URL or image data URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("image URL must use http or https")
	}
	if u.Host == "" {
		return nil, errors.New("image URL must include a host")
	}
	return &imageInput{url: raw}, nil
}

func parseImageDataURL(raw string) (*imageInput, error) {
	comma := strings.IndexByte(raw, ',')
	if comma < 0 {
		return nil, errors.New("invalid image data URL")
	}
	meta := strings.ToLower(raw[len("data:"):comma])
	if !strings.HasSuffix(meta, ";base64") {
		return nil, errors.New("image data URL must be base64-encoded")
	}
	mimeType := strings.TrimSuffix(meta, ";base64")
	ext, ok := allowedImageMIME[mimeType]
	if !ok {
		trimmed := strings.TrimSpace(mimeType)
		if trimmed == "" {
			trimmed = "(none)"
		}
		return nil, fmt.Errorf(
			"unsupported image MIME type %q; allowed: image/jpeg, image/png, image/webp, image/gif",
			trimmed)
	}

	encoded := raw[comma+1:]
	if len(encoded) > base64.StdEncoding.EncodedLen(maxImageBytes)+4 {
		return nil, fmt.Errorf("image is larger than the %d byte (10 MiB) limit", maxImageBytes)
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, errors.New("invalid base64 image data")
	}
	if len(data) == 0 {
		return nil, errors.New("image data is empty")
	}
	if len(data) > maxImageBytes {
		return nil, fmt.Errorf("image is larger than the %d byte (10 MiB) limit", maxImageBytes)
	}
	return &imageInput{
		mime:     mimeType,
		filename: "image" + ext,
		data:     data,
	}, nil
}

type sendPhotoPayload struct {
	ChatID              int64  `json:"chat_id"`
	Photo               string `json:"photo"`
	Caption             string `json:"caption,omitempty"`
	ReplyToMessageID    int64  `json:"reply_to_message_id,omitempty"`
	DisableNotification bool   `json:"disable_notification,omitempty"`
}

func (p sendPhotoPayload) validate() error {
	if p.ChatID == 0 {
		return errors.New("chat_id is required")
	}
	if p.Photo == "" {
		return errors.New("image is required")
	}
	if utf8.RuneCountInString(p.Caption) > maxCaptionRunes {
		return fmt.Errorf("caption is longer than Telegram's %d character limit", maxCaptionRunes)
	}
	return nil
}

// sendToChat delivers either a text message or a photo to one chat. When img is
// nil it preserves the original sendMessage behavior; otherwise it calls
// sendPhoto, using a JSON URL field for remote images or multipart upload for
// data URLs.
func sendToChat(ctx context.Context, chatID int64, text string, replyTo int64, disableNotification bool, img *imageInput) (json.RawMessage, error) {
	if img == nil {
		payload := sendMessagePayload{
			ChatID:              chatID,
			Text:                text,
			ReplyToMessageID:    replyTo,
			DisableNotification: disableNotification,
		}
		if err := payload.validate(); err != nil {
			return nil, err
		}
		return callTelegram(ctx, "sendMessage", payload)
	}

	if img.isURL() {
		payload := sendPhotoPayload{
			ChatID:              chatID,
			Photo:               img.url,
			Caption:             text,
			ReplyToMessageID:    replyTo,
			DisableNotification: disableNotification,
		}
		if err := payload.validate(); err != nil {
			return nil, err
		}
		return callTelegram(ctx, "sendPhoto", payload)
	}

	if chatID == 0 {
		return nil, errors.New("chat_id is required")
	}
	if utf8.RuneCountInString(text) > maxCaptionRunes {
		return nil, fmt.Errorf("caption is longer than Telegram's %d character limit", maxCaptionRunes)
	}
	fields := map[string]string{
		"chat_id": strconv.FormatInt(chatID, 10),
	}
	if text != "" {
		fields["caption"] = text
	}
	if replyTo != 0 {
		fields["reply_to_message_id"] = strconv.FormatInt(replyTo, 10)
	}
	if disableNotification {
		fields["disable_notification"] = "true"
	}
	return callTelegramMultipart(ctx, "sendPhoto", fields, "photo", img.filename, img.mime, img.data)
}

// callTelegramMultipart posts fields and a file as multipart/form-data to a
// Telegram Bot API method, sharing the timeout and 429 retry behavior of
// callTelegramBody.
func callTelegramMultipart(ctx context.Context, method string, fields map[string]string, fileField, filename, contentType string, file []byte) (json.RawMessage, error) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)

	for name, value := range fields {
		if err := writer.WriteField(name, value); err != nil {
			return nil, fmt.Errorf("encode %s payload: %w", method, err)
		}
	}
	if fileField != "" {
		header := make(textproto.MIMEHeader)
		header.Set("Content-Disposition",
			fmt.Sprintf(`form-data; name="%s"; filename="%s"`, fileField, filename))
		header.Set("Content-Type", contentType)
		part, err := writer.CreatePart(header)
		if err != nil {
			return nil, fmt.Errorf("encode %s payload: %w", method, err)
		}
		if _, err := part.Write(file); err != nil {
			return nil, fmt.Errorf("encode %s payload: %w", method, err)
		}
	}
	if err := writer.Close(); err != nil {
		return nil, fmt.Errorf("encode %s payload: %w", method, err)
	}

	return callTelegramBody(ctx, method, writer.FormDataContentType(), buf.Bytes())
}
