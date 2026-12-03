// Package function implements the AgentDM Telegram bot HTTP endpoints:
//
//	POST /telegram/webhook  receives updates from Telegram (secret-token protected)
//	POST /telegram/setup    registers the webhook with Telegram (admin protected)
//	POST /send              manually sends a Telegram message (admin protected)
//	GET  /healthz           liveness probe
package function

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/GoogleCloudPlatform/functions-framework-go/functions"
)

const (
	telegramAPIBase = "https://api.telegram.org"
	maxBodyBytes    = 1 << 20 // 1 MiB
	maxTextRunes    = 4096    // Telegram's per-message limit
)

var (
	botToken      = os.Getenv("TELEGRAM_BOT_TOKEN")
	webhookSecret = os.Getenv("TELEGRAM_WEBHOOK_SECRET")
	adminToken    = os.Getenv("AGENTDM_ADMIN_TOKEN")
	publicBaseURL = strings.TrimSuffix(os.Getenv("PUBLIC_BASE_URL"), "/")

	mux = newMux()
)

func init() {
	functions.HTTP("AgentDMHTTP", mux.ServeHTTP)
}

func newMux() *http.ServeMux {
	m := http.NewServeMux()
	m.HandleFunc("/healthz", handleHealth)
	m.HandleFunc("/telegram/webhook", handleTelegramWebhook)
	m.HandleFunc("/telegram/setup", handleTelegramSetup)
	m.HandleFunc("/clients", handleClients)
	m.HandleFunc("/send", handleSend)
	return m
}

func handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"time":   time.Now().UTC(),
	})
}

// handleTelegramWebhook receives updates pushed by Telegram. Telegram expects a
// fast 2xx response; failures are logged and acknowledged to avoid retry storms
// that would duplicate replies.
func handleTelegramWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if webhookSecret == "" {
		writeJSON(w, http.StatusServiceUnavailable, errBody("TELEGRAM_WEBHOOK_SECRET is not configured"))
		return
	}
	got := r.Header.Get("X-Telegram-Bot-Api-Secret-Token")
	if subtle.ConstantTimeCompare([]byte(got), []byte(webhookSecret)) != 1 {
		writeJSON(w, http.StatusUnauthorized, errBody("invalid webhook secret"))
		return
	}

	defer r.Body.Close()
	var update Update
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes)).Decode(&update); err != nil {
		writeJSON(w, http.StatusBadRequest, errBody("invalid Telegram update: "+err.Error()))
		return
	}

	if err := handleUpdate(r.Context(), update); err != nil {
		log.Printf("handle update %d: %v", update.UpdateID, err)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleSend manually sends a message to one chat, or to every known client
// when chat_id is "all". This is the endpoint for operational messages that do
// not originate from Telegram.
func handleSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if !requireAdmin(w, r) {
		return
	}

	var req sendRequest
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, errBody(err.Error()))
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		writeJSON(w, http.StatusBadRequest, errBody("text is required"))
		return
	}
	if utf8.RuneCountInString(req.Text) > maxTextRunes {
		writeJSON(w, http.StatusBadRequest, errBody(
			fmt.Sprintf("text is longer than Telegram's %d character limit", maxTextRunes)))
		return
	}

	if req.ChatID.All {
		clients, err := store.list(r.Context())
		if err != nil {
			log.Printf("list clients for broadcast: %v", err)
			writeJSON(w, http.StatusBadGateway, errBody(err.Error()))
			return
		}
		writeJSON(w, http.StatusOK, broadcast(r.Context(), clients, req))
		return
	}

	if req.ChatID.ID == 0 {
		writeJSON(w, http.StatusBadRequest, errBody(`chat_id is required (number or "all")`))
		return
	}

	payload := sendMessagePayload{
		ChatID:              req.ChatID.ID,
		Text:                req.Text,
		ReplyToMessageID:    req.ReplyToMessageID,
		DisableNotification: req.DisableNotification,
	}
	raw, err := callTelegram(r.Context(), "sendMessage", payload)
	if err != nil {
		log.Printf("manual send to chat %d failed: %v", req.ChatID.ID, err)
		writeJSON(w, http.StatusBadGateway, errBody(err.Error()))
		return
	}

	var res messageResult
	_ = json.Unmarshal(raw, &res)
	log.Printf("manually sent message %d to chat %d", res.MessageID, req.ChatID.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"message_id": res.MessageID,
	})
}

// broadcast sends the same message to every known client. Sends are paced to
// stay under Telegram's per-chat rate limits; failures are reported per chat.
func broadcast(ctx context.Context, clients []Client, req sendRequest) broadcastResult {
	result := broadcastResult{OK: true, Broadcast: true, Total: len(clients)}

	for i, client := range clients {
		if i > 0 {
			select {
			case <-time.After(50 * time.Millisecond):
			case <-ctx.Done():
				result.OK = false
				result.Errors = append(result.Errors, "broadcast interrupted: "+ctx.Err().Error())
				return result
			}
		}

		payload := sendMessagePayload{
			ChatID:              client.ChatID,
			Text:                req.Text,
			DisableNotification: req.DisableNotification,
		}
		if _, err := callTelegram(ctx, "sendMessage", payload); err != nil {
			result.Failed++
			log.Printf("broadcast to chat %d failed: %v", client.ChatID, err)
			if len(result.Errors) < 20 {
				result.Errors = append(result.Errors, fmt.Sprintf("%d: %v", client.ChatID, err))
			}
			continue
		}
		result.Sent++
	}
	return result
}

// handleClients lists the chats that have messaged the bot.
func handleClients(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	if !requireAdmin(w, r) {
		return
	}
	clients, err := store.list(r.Context())
	if err != nil {
		log.Printf("list clients: %v", err)
		writeJSON(w, http.StatusBadGateway, errBody(err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"count":   len(clients),
		"clients": clients,
	})
}

type sendRequest struct {
	ChatID              chatTarget `json:"chat_id"`
	Text                string     `json:"text"`
	ReplyToMessageID    int64      `json:"reply_to_message_id,omitempty"`
	DisableNotification bool       `json:"disable_notification,omitempty"`
}

type broadcastResult struct {
	OK        bool     `json:"ok"`
	Broadcast bool     `json:"broadcast"`
	Total     int      `json:"total"`
	Sent      int      `json:"sent"`
	Failed    int      `json:"failed"`
	Errors    []string `json:"errors,omitempty"`
}

// chatTarget accepts either a numeric chat ID or the string "all".
type chatTarget struct {
	All bool
	ID  int64
}

func (t *chatTarget) UnmarshalJSON(b []byte) error {
	if len(b) == 0 {
		return errors.New("chat_id is required")
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if strings.EqualFold(s, "all") {
			t.All = true
			return nil
		}
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return errors.New(`chat_id must be a number or "all"`)
		}
		t.ID = id
		return nil
	}
	var id int64
	if err := json.Unmarshal(b, &id); err != nil {
		return errors.New(`chat_id must be a number or "all"`)
	}
	t.ID = id
	return nil
}

// handleTelegramSetup registers the webhook URL with Telegram. Requires admin
// authentication. Uses PUBLIC_BASE_URL when set, otherwise derives the URL from
// the incoming request (Cloud Run terminates TLS, so https is assumed).
func handleTelegramSetup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if !requireAdmin(w, r) {
		return
	}

	base := publicBaseURL
	if base == "" {
		proto := r.Header.Get("X-Forwarded-Proto")
		if proto == "" {
			proto = "https"
		}
		base = proto + "://" + r.Host
	}
	webhookURL := base + "/telegram/webhook"

	payload := map[string]any{
		"url":             webhookURL,
		"allowed_updates": []string{"message", "edited_message"},
	}
	if webhookSecret != "" {
		payload["secret_token"] = webhookSecret
	}

	raw, err := callTelegram(r.Context(), "setWebhook", payload)
	if err != nil {
		log.Printf("setWebhook failed: %v", err)
		writeJSON(w, http.StatusBadGateway, errBody(err.Error()))
		return
	}
	log.Printf("registered Telegram webhook at %s", webhookURL)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"webhook_url": webhookURL,
		"result":      json.RawMessage(raw),
	})
}

func handleUpdate(ctx context.Context, u Update) error {
	msg := u.Message
	if msg == nil {
		msg = u.EditedMessage
	}
	if msg == nil || msg.From == nil || msg.From.IsBot {
		return nil
	}
	if err := store.record(ctx, msg.Chat); err != nil {
		log.Printf("record client %d: %v", msg.Chat.ID, err)
	}
	if strings.TrimSpace(msg.Text) == "" {
		return nil
	}

	reply := agentReply(msg)
	if reply == "" {
		return nil
	}
	return sendTelegramMessage(ctx, msg.Chat.ID, reply, msg.MessageID)
}

// agentReply decides how the bot responds to an inbound message.
func agentReply(msg *Message) string {
	text := strings.TrimSpace(msg.Text)
	switch {
	case text == "/start":
		return "Hi! I'm AgentDM. Send me a message and I'll respond."
	case text == "/help":
		return "Commands:\n/start - introduction\n/help - this message\n\nAnything else is passed to the agent."
	case strings.HasPrefix(text, "/"):
		command := strings.Fields(text)[0]
		return fmt.Sprintf("Unknown command %s. Try /help.", command)
	default:
		// TODO: hand the message off to the AgentDM agent and return its reply.
		return fmt.Sprintf("Echo: %s", text)
	}
}

type sendMessagePayload struct {
	ChatID              int64  `json:"chat_id"`
	Text                string `json:"text"`
	ReplyToMessageID    int64  `json:"reply_to_message_id,omitempty"`
	DisableNotification bool   `json:"disable_notification,omitempty"`
}

func (p sendMessagePayload) validate() error {
	if p.ChatID == 0 {
		return errors.New("chat_id is required")
	}
	if strings.TrimSpace(p.Text) == "" {
		return errors.New("text is required")
	}
	if utf8.RuneCountInString(p.Text) > maxTextRunes {
		return fmt.Errorf("text is longer than Telegram's %d character limit", maxTextRunes)
	}
	return nil
}

func sendTelegramMessage(ctx context.Context, chatID int64, text string, replyTo int64) error {
	p := sendMessagePayload{ChatID: chatID, Text: text, ReplyToMessageID: replyTo}
	if err := p.validate(); err != nil {
		return err
	}
	_, err := callTelegram(ctx, "sendMessage", p)
	return err
}

type telegramEnvelope struct {
	OK          bool   `json:"ok"`
	Description string `json:"description"`
	ErrorCode   int    `json:"error_code"`
	Parameters  struct {
		RetryAfter int `json:"retry_after"`
	} `json:"parameters"`
	Result json.RawMessage `json:"result"`
}

type messageResult struct {
	MessageID int64 `json:"message_id"`
}

// callTelegram invokes a Telegram Bot API method. The bot token is part of the
// URL, so the URL is never logged. A 429 response is retried once after the
// server-provided delay.
func callTelegram(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	if botToken == "" {
		return nil, errors.New("TELEGRAM_BOT_TOKEN is not configured")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode %s payload: %w", method, err)
	}

	url := telegramAPIBase + "/bot" + botToken + "/" + method
	client := &http.Client{Timeout: 15 * time.Second}

	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")

		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("call telegram %s: %w", method, err)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("read telegram response: %w", err)
		}

		var env telegramEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return nil, fmt.Errorf("decode telegram response (HTTP %d): %w", resp.StatusCode, err)
		}
		if env.OK {
			return env.Result, nil
		}
		if env.ErrorCode == http.StatusTooManyRequests && attempt == 0 {
			wait := time.Duration(env.Parameters.RetryAfter) * time.Second
			if wait <= 0 || wait > 30*time.Second {
				wait = time.Second
			}
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			continue
		}
		return nil, fmt.Errorf("telegram %s failed: %d %s", method, env.ErrorCode, env.Description)
	}
}

// Update is the subset of a Telegram update that the bot handles.
type Update struct {
	UpdateID      int64    `json:"update_id"`
	Message       *Message `json:"message"`
	EditedMessage *Message `json:"edited_message"`
}

type Message struct {
	MessageID int64  `json:"message_id"`
	From      *User  `json:"from"`
	Chat      Chat   `json:"chat"`
	Date      int64  `json:"date"`
	Text      string `json:"text"`
}

type Chat struct {
	ID        int64  `json:"id"`
	Type      string `json:"type"`
	Title     string `json:"title"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
}

type User struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
}

func requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	if adminToken == "" {
		writeJSON(w, http.StatusServiceUnavailable, errBody("AGENTDM_ADMIN_TOKEN is not configured"))
		return false
	}
	header := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) ||
		subtle.ConstantTimeCompare([]byte(strings.TrimSpace(header[len(prefix):])), []byte(adminToken)) != 1 {
		w.Header().Set("WWW-Authenticate", `Bearer realm="agentdm"`)
		writeJSON(w, http.StatusUnauthorized, errBody("invalid or missing admin token"))
		return false
	}
	return true
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.Printf("encode response: %v", err)
	}
}

func errBody(msg string) map[string]any {
	return map[string]any{"ok": false, "error": msg}
}

func methodNotAllowed(w http.ResponseWriter, allowed ...string) {
	w.Header().Set("Allow", strings.Join(allowed, ", "))
	writeJSON(w, http.StatusMethodNotAllowed, errBody("method not allowed"))
}
