package function

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type capturedTelegramRequest struct {
	path        string
	contentType string
	body        []byte
}

func withFakeTelegram(t *testing.T, handler http.HandlerFunc) (*httptest.Server, <-chan capturedTelegramRequest) {
	t.Helper()
	requests := make(chan capturedTelegramRequest, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests <- capturedTelegramRequest{
			path:        r.URL.Path,
			contentType: r.Header.Get("Content-Type"),
			body:        body,
		}
		if handler != nil {
			handler(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":77}}`)
	}))

	prevBase, prevAdmin, prevToken := telegramAPIBase, adminToken, botToken
	telegramAPIBase = srv.URL
	adminToken = "test-admin-token"
	botToken = "test-bot-token"
	t.Cleanup(func() {
		srv.Close()
		telegramAPIBase = prevBase
		adminToken = prevAdmin
		botToken = prevToken
	})
	return srv, requests
}

func postSend(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/send", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer test-admin-token")
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	return rec
}

func decodeJSONMap(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return body
}

func TestSendURLImageUsesSendPhotoJSON(t *testing.T) {
	_, requests := withFakeTelegram(t, nil)

	rec := postSend(t, `{
		"chat_id": 42,
		"image": "https://example.com/cat.png",
		"text": "caption",
		"reply_to_message_id": 7,
		"disable_notification": true
	}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	resp := decodeJSONMap(t, rec)
	if resp["ok"] != true || resp["message_id"] != float64(77) {
		t.Fatalf("response = %v", resp)
	}

	got := <-requests
	if got.path != "/bottest-bot-token/sendPhoto" {
		t.Fatalf("path = %q, want sendPhoto", got.path)
	}
	if ct, _, _ := mime.ParseMediaType(got.contentType); ct != "application/json" {
		t.Fatalf("content type = %q, want application/json", got.contentType)
	}
	var payload map[string]any
	if err := json.Unmarshal(got.body, &payload); err != nil {
		t.Fatalf("decode sendPhoto payload: %v", err)
	}
	if payload["chat_id"] != float64(42) {
		t.Fatalf("chat_id = %v, want 42", payload["chat_id"])
	}
	if payload["photo"] != "https://example.com/cat.png" {
		t.Fatalf("photo = %v", payload["photo"])
	}
	if payload["caption"] != "caption" {
		t.Fatalf("caption = %v, want caption", payload["caption"])
	}
	if payload["reply_to_message_id"] != float64(7) {
		t.Fatalf("reply_to_message_id = %v, want 7", payload["reply_to_message_id"])
	}
	if payload["disable_notification"] != true {
		t.Fatalf("disable_notification = %v, want true", payload["disable_notification"])
	}
	if _, hasText := payload["text"]; hasText {
		t.Fatalf("sendPhoto payload must not contain text: %v", payload)
	}

	// Caption is optional with an image, and omitted when empty.
	rec = postSend(t, `{"chat_id": 42, "image": "https://example.com/cat.png"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("image-only status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	got = <-requests
	payload = nil
	if err := json.Unmarshal(got.body, &payload); err != nil {
		t.Fatalf("decode image-only payload: %v", err)
	}
	if _, hasCaption := payload["caption"]; hasCaption {
		t.Fatalf("empty caption must be omitted: %v", payload)
	}
}

func TestSendDataURLImageUsesMultipartSendPhoto(t *testing.T) {
	_, requests := withFakeTelegram(t, nil)

	rawImage := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3, 4}
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(rawImage)
	reqBody, err := json.Marshal(map[string]any{
		"chat_id":              42,
		"image":                dataURL,
		"text":                 "caption",
		"reply_to_message_id":  9,
		"disable_notification": true,
	})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	rec := postSend(t, string(reqBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	resp := decodeJSONMap(t, rec)
	if resp["ok"] != true || resp["message_id"] != float64(77) {
		t.Fatalf("response = %v", resp)
	}

	got := <-requests
	if got.path != "/bottest-bot-token/sendPhoto" {
		t.Fatalf("path = %q, want sendPhoto", got.path)
	}
	mediaType, params, err := mime.ParseMediaType(got.contentType)
	if err != nil {
		t.Fatalf("parse content type %q: %v", got.contentType, err)
	}
	if mediaType != "multipart/form-data" {
		t.Fatalf("content type = %q, want multipart/form-data", mediaType)
	}
	boundary := params["boundary"]
	if boundary == "" {
		t.Fatal("multipart content type has no boundary")
	}

	mr := multipart.NewReader(bytes.NewReader(got.body), boundary)
	fields := map[string]string{}
	var fileData []byte
	var fileName, fileType string
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read multipart part: %v", err)
		}
		data, err := io.ReadAll(part)
		part.Close()
		if err != nil {
			t.Fatalf("read part body: %v", err)
		}
		name := part.FormName()
		if name == "photo" {
			fileData = data
			fileName = part.FileName()
			fileType = part.Header.Get("Content-Type")
			continue
		}
		fields[name] = string(data)
	}

	if fields["chat_id"] != "42" {
		t.Fatalf("chat_id field = %q, want 42", fields["chat_id"])
	}
	if fields["caption"] != "caption" {
		t.Fatalf("caption field = %q, want caption", fields["caption"])
	}
	if fields["reply_to_message_id"] != "9" {
		t.Fatalf("reply_to_message_id field = %q, want 9", fields["reply_to_message_id"])
	}
	if fields["disable_notification"] != "true" {
		t.Fatalf("disable_notification field = %q, want true", fields["disable_notification"])
	}
	if fileName != "image.png" {
		t.Fatalf("photo filename = %q, want image.png", fileName)
	}
	if fileType != "image/png" {
		t.Fatalf("photo content type = %q, want image/png", fileType)
	}
	if !bytes.Equal(fileData, rawImage) {
		t.Fatalf("photo bytes = %v, want %v", fileData, rawImage)
	}
}

func TestSendImageCaptionTooLong(t *testing.T) {
	_, requests := withFakeTelegram(t, nil)
	body, err := json.Marshal(map[string]any{
		"chat_id": 42,
		"image":   "https://example.com/cat.png",
		"text":    strings.Repeat("a", maxCaptionRunes+1),
	})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	rec := postSend(t, string(body))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
	resp := decodeJSONMap(t, rec)
	if resp["ok"] != false || !strings.Contains(fmt.Sprint(resp["error"]), "1024") {
		t.Fatalf("response = %v, want 1024 caption error", resp)
	}
	if len(requests) != 0 {
		t.Fatalf("telegram calls = %d, want 0", len(requests))
	}
}

func TestSendInvalidImageRejected(t *testing.T) {
	_, requests := withFakeTelegram(t, nil)
	cases := []struct {
		name  string
		image string
	}{
		{"ftp url", "ftp://example.com/cat.png"},
		{"missing host", "http://"},
		{"not a url", "not a url"},
		{"non image data url", "data:text/plain;base64,AAAA"},
		{"unsupported svg", "data:image/svg+xml;base64,AAAA"},
		{"invalid base64", "data:image/png;base64,not base64!!"},
		{"non base64 data url", "data:image/png,AAAA"},
		{"empty image data", "data:image/png;base64,"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{
				"chat_id": 42,
				"image":   tt.image,
			})
			if err != nil {
				t.Fatalf("marshal request: %v", err)
			}
			rec := postSend(t, string(body))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
			}
			resp := decodeJSONMap(t, rec)
			if resp["ok"] != false || fmt.Sprint(resp["error"]) == "" {
				t.Fatalf("response = %v, want ok:false with error", resp)
			}
		})
	}
	if len(requests) != 0 {
		t.Fatalf("telegram calls = %d, want 0", len(requests))
	}
}

func TestSendImageTooLargeRejected(t *testing.T) {
	_, requests := withFakeTelegram(t, nil)
	big := make([]byte, maxImageBytes+1)
	body, err := json.Marshal(map[string]any{
		"chat_id": 42,
		"image":   "data:image/png;base64," + base64.StdEncoding.EncodeToString(big),
	})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	rec := postSend(t, string(body))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
	resp := decodeJSONMap(t, rec)
	if resp["ok"] != false || !strings.Contains(fmt.Sprint(resp["error"]), "10 MiB") {
		t.Fatalf("response = %v, want too-large error", resp)
	}
	if len(requests) != 0 {
		t.Fatalf("telegram calls = %d, want 0", len(requests))
	}
}

func TestSendBodyTooLargeRejected(t *testing.T) {
	_, requests := withFakeTelegram(t, nil)
	// Valid JSON prefix padded beyond the 16 MiB /send limit.
	body := `{"chat_id":42,"text":"` + strings.Repeat("a", maxSendBodyBytes) + `"}`
	rec := postSend(t, body)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
	resp := decodeJSONMap(t, rec)
	if resp["ok"] != false || !strings.Contains(fmt.Sprint(resp["error"]), "too large") {
		t.Fatalf("response = %v, want too-large error", resp)
	}
	if len(requests) != 0 {
		t.Fatalf("telegram calls = %d, want 0", len(requests))
	}
}

func TestSendMissingTextAndImagePreservesError(t *testing.T) {
	_, requests := withFakeTelegram(t, nil)
	rec := postSend(t, `{"chat_id": 42}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
	resp := decodeJSONMap(t, rec)
	if resp["ok"] != false || resp["error"] != "text is required" {
		t.Fatalf("response = %v, want text is required", resp)
	}
	if len(requests) != 0 {
		t.Fatalf("telegram calls = %d, want 0", len(requests))
	}
}

func TestSendTextOnlyUnchanged(t *testing.T) {
	_, requests := withFakeTelegram(t, nil)
	rec := postSend(t, `{"chat_id": 42, "text": "hello"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	got := <-requests
	if got.path != "/bottest-bot-token/sendMessage" {
		t.Fatalf("path = %q, want sendMessage", got.path)
	}
	var payload map[string]any
	if err := json.Unmarshal(got.body, &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if payload["chat_id"] != float64(42) || payload["text"] != "hello" {
		t.Fatalf("payload = %v", payload)
	}
	if _, hasImage := payload["image"]; hasImage {
		t.Fatalf("text-only payload must not contain image: %v", payload)
	}

	tooLong, err := json.Marshal(map[string]any{
		"chat_id": 42,
		"text":    strings.Repeat("a", maxTextRunes+1),
	})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	rec = postSend(t, string(tooLong))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("long text status = %d, want 400", rec.Code)
	}
	if len(requests) != 0 {
		t.Fatalf("telegram calls = %d, want 0", len(requests))
	}
}

func TestBroadcastImageUsesSendPhoto(t *testing.T) {
	requests := make(chan capturedTelegramRequest, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		requests <- capturedTelegramRequest{
			path:        r.URL.Path,
			contentType: r.Header.Get("Content-Type"),
			body:        body,
		}
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		w.Header().Set("Content-Type", "application/json")
		if payload["chat_id"] == float64(2) {
			fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"Bad Request"}`)
			return
		}
		fmt.Fprint(w, `{"ok":true,"result":{"message_id":77}}`)
	}))
	defer srv.Close()

	prevBase, prevToken := telegramAPIBase, botToken
	telegramAPIBase = srv.URL
	botToken = "test-bot-token"
	t.Cleanup(func() {
		telegramAPIBase = prevBase
		botToken = prevToken
	})

	img, err := parseImageInput("https://example.com/chart.png")
	if err != nil {
		t.Fatalf("parseImageInput: %v", err)
	}
	req := sendRequest{
		ChatID: chatTarget{All: true},
		Text:   "announcement",
		Image:  "https://example.com/chart.png",
	}
	clients := []Client{{ChatID: 1}, {ChatID: 2}}
	result := broadcast(context.Background(), clients, req, img)

	if !result.OK || !result.Broadcast || result.Total != 2 || result.Sent != 1 || result.Failed != 1 {
		t.Fatalf("broadcast result = %+v, want 2 total, 1 sent, 1 failed", result)
	}
	if len(result.Errors) != 1 {
		t.Fatalf("broadcast errors = %v, want 1", result.Errors)
	}

	for i := 0; i < 2; i++ {
		got := <-requests
		if got.path != "/bottest-bot-token/sendPhoto" {
			t.Fatalf("request %d path = %q, want sendPhoto", i, got.path)
		}
		var payload map[string]any
		if err := json.Unmarshal(got.body, &payload); err != nil {
			t.Fatalf("decode broadcast payload: %v", err)
		}
		if payload["photo"] != "https://example.com/chart.png" || payload["caption"] != "announcement" {
			t.Fatalf("broadcast payload = %v", payload)
		}
		if payload["chat_id"] != float64(i+1) {
			t.Fatalf("broadcast chat_id = %v, want %d", payload["chat_id"], i+1)
		}
	}
}
