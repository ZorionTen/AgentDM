// Package function implements the AgentDM Telegram bot HTTP endpoints:
//
//	POST /telegram/webhook  receives updates from Telegram (secret-token protected)
//	POST /telegram/setup    registers the webhook with Telegram (admin protected)
//	POST /send              manually sends a Telegram message (admin or agent token)
//	GET  /clients           lists chats known to the bot (admin or agent token)
//	POST /auth/device       starts an agent device pairing
//	POST /auth/token        exchanges a device code for an agent token
//	GET  /auth/me           describes the caller's credential
//	POST /auth/revoke       revokes an agent token
//	GET  /agents            lists agents (admin protected)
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
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/GoogleCloudPlatform/functions-framework-go/functions"
)

var telegramAPIBase = "https://api.telegram.org"

const (
	maxBodyBytes     = 1 << 20  // 1 MiB
	maxSendBodyBytes = 16 << 20 // 16 MiB, to carry a base64 10 MiB image
	maxTextRunes     = 4096     // Telegram's per-message limit
	maxCaptionRunes  = 1024     // Telegram's photo caption limit
	maxImageBytes    = 10 << 20 // 10 MiB decoded image limit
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
	m.HandleFunc("/auth/device", handleAuthDevice)
	m.HandleFunc("/auth/token", handleAuthToken)
	m.HandleFunc("/auth/me", handleAuthMe)
	m.HandleFunc("/auth/revoke", handleAuthRevoke)
	m.HandleFunc("/agents", handleAgents)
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
// when chat_id is "all". Admin tokens may target any chat; agent tokens are
// limited to the chats that approved them and may not broadcast.
func handleSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	p, err := authenticate(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}

	var req sendRequest
	if err := decodeSendJSON(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, errBody(err.Error()))
		return
	}
	var img *imageInput
	if req.Image != "" {
		img, err = parseImageInput(req.Image)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, errBody(err.Error()))
			return
		}
		if utf8.RuneCountInString(req.Text) > maxCaptionRunes {
			writeJSON(w, http.StatusBadRequest, errBody(
				fmt.Sprintf("caption is longer than Telegram's %d character limit", maxCaptionRunes)))
			return
		}
	} else {
		if strings.TrimSpace(req.Text) == "" {
			writeJSON(w, http.StatusBadRequest, errBody("text is required"))
			return
		}
		if utf8.RuneCountInString(req.Text) > maxTextRunes {
			writeJSON(w, http.StatusBadRequest, errBody(
				fmt.Sprintf("text is longer than Telegram's %d character limit", maxTextRunes)))
			return
		}
	}
	if status, msg, ok := authorizeSend(p, req.ChatID); !ok {
		writeJSON(w, status, errBody(msg))
		return
	}

	if req.ChatID.All {
		clients, err := store.list(r.Context())
		if err != nil {
			log.Printf("list clients for broadcast: %v", err)
			writeJSON(w, http.StatusBadGateway, errBody(err.Error()))
			return
		}
		writeJSON(w, http.StatusOK, broadcast(r.Context(), clients, req, img))
		return
	}

	raw, err := sendToChat(r.Context(), req.ChatID.ID, req.Text, req.ReplyToMessageID, req.DisableNotification, img)
	if err != nil {
		log.Printf("manual send to chat %d failed: %v", req.ChatID.ID, err)
		writeJSON(w, http.StatusBadGateway, errBody(err.Error()))
		return
	}

	var res messageResult
	_ = json.Unmarshal(raw, &res)
	log.Printf("manually sent message %d to chat %d", res.MessageID, req.ChatID.ID)
	if !p.Admin && p.Agent != nil {
		if err := store.touchAgent(r.Context(), p.Agent.ID); err != nil {
			log.Printf("touch agent %s: %v", p.Agent.ID, err)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"message_id": res.MessageID,
	})
}

// broadcast sends the same message to every known client. Sends are paced to
// stay under Telegram's per-chat rate limits; failures are reported per chat.
func broadcast(ctx context.Context, clients []Client, req sendRequest, img *imageInput) broadcastResult {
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

		if _, err := sendToChat(ctx, client.ChatID, req.Text, 0, req.DisableNotification, img); err != nil {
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

// handleClients lists the chats that have messaged the bot. Agent tokens only
// see the chats they are paired with.
func handleClients(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	p, err := authenticate(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	clients, err := store.list(r.Context())
	if err != nil {
		log.Printf("list clients: %v", err)
		writeJSON(w, http.StatusBadGateway, errBody(err.Error()))
		return
	}
	if !p.Admin {
		if p.Agent == nil {
			writeAuthError(w, authenticationFailed(http.StatusUnauthorized, "invalid or missing token"))
			return
		}
		if !p.Agent.hasScope(scopeClients) {
			writeJSON(w, http.StatusForbidden, errBody("token is not allowed to list chats"))
			return
		}
		clients = filterClients(clients, p.Agent.ChatIDs)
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
	Image               string     `json:"image,omitempty"`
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

	webhookURL := requestBaseURL(r) + "/telegram/webhook"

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

	reply := agentReply(ctx, msg)
	if reply == "" {
		return nil
	}
	return sendTelegramMessage(ctx, msg.Chat.ID, reply, msg.MessageID)
}

const helpText = "Commands:\n" +
	"/start - introduction\n" +
	"/help - this message\n" +
	"/pair CODE - approve a pending agent pairing\n" +
	"/agents - list agents paired with this chat\n" +
	"/revoke <id|name> - revoke an agent paired with this chat\n\n" +
	"Anything else is passed to the agent and echoed back."

// agentReply decides how the bot responds to an inbound message.
func agentReply(ctx context.Context, msg *Message) string {
	text := strings.TrimSpace(msg.Text)

	if code, ok := pairingCodeFromText(text); ok {
		return handlePairCommand(ctx, msg.Chat.ID, code)
	}

	command, arg := telegramCommand(text)
	switch command {
	case "/start":
		// A t.me deep link usually arrives as "/start pair_CODE", but when the
		// chat was already started Telegram's Start button sends a bare
		// "/start". Tell the human how to finish pairing in that case.
		return startText
	case "/help":
		return helpText
	case "/pair":
		return "Send the pairing code shown by your agent, for example /pair ABCD-EFGH."
	case "/agents":
		return agentsReply(ctx, msg.Chat.ID)
	case "/revoke":
		return revokeReply(ctx, msg.Chat.ID, arg)
	}
	if strings.HasPrefix(command, "/") {
		return fmt.Sprintf("Unknown command %s. Try /help.", command)
	}
	// Accept the code on its own too: after a bare /start the human may paste
	// or type the code as a separate message. Only report a pairing failure for
	// text that actually looks like a code; everything else stays an echo.
	if looksLikeUserCode(text) {
		if reply := handlePairCommand(ctx, msg.Chat.ID, normalizeUserCode(text)); reply != pairingFailureText {
			return reply
		}
	}
	return fmt.Sprintf("Echo: %s", text)
}

const startText = "Hi! I'm AgentDM.\n\n" +
	"To pair an agent, send the code shown by `agentdm login`, for example:\n" +
	"/pair ABCD-EFGH\n\n" +
	"Once an agent is paired, this chat can receive its messages."

// looksLikeUserCode reports whether text is plausibly a pairing code on its
// own: short, alphanumeric, and normalizing to exactly userCodeLength.
func looksLikeUserCode(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || len(trimmed) > 12 {
		return false
	}
	for _, r := range trimmed {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != ' ' {
			return false
		}
	}
	return len(normalizeUserCode(trimmed)) == userCodeLength
}

// telegramCommand splits a message into its lower-cased command and the rest of
// the text. The @botname suffix used in groups is stripped.
func telegramCommand(text string) (command, arg string) {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return "", ""
	}
	command = fields[0]
	if i := strings.IndexByte(command, '@'); i > 0 {
		command = command[:i]
	}
	return strings.ToLower(command), strings.Join(fields[1:], " ")
}

// pairingCodeFromText extracts a pairing code from "/pair CODE" or
// "/start pair_CODE".
func pairingCodeFromText(text string) (string, bool) {
	command, arg := telegramCommand(text)
	switch command {
	case "/pair":
		if arg == "" {
			return "", false
		}
		return normalizeUserCode(arg), true
	case "/start":
		if len(arg) >= 4 && strings.EqualFold(arg[:4], "pair") {
			arg = arg[4:]
		}
		// Also accept "/start ABCD-EFGH" so a manually edited deep link works.
		// Anything else falls through to the normal /start instructions.
		code := normalizeUserCode(arg)
		if len(code) == userCodeLength {
			return code, true
		}
		return "", false
	}
	return "", false
}

// handlePairCommand approves a pending pairing for the chat that sent the code.
func handlePairCommand(ctx context.Context, chatID int64, code string) string {
	key := strconv.FormatInt(chatID, 10)
	if pairFailures.exceeded(key) {
		return pairingFailureText
	}

	code = normalizeUserCode(code)
	if len(code) != userCodeLength {
		pairFailures.fail(key)
		return pairingFailureText
	}

	p, err := store.pendingPairingByUserCode(ctx, formatUserCode(code))
	if err != nil {
		log.Printf("look up pairing for chat %d: %v", chatID, err)
		pairFailures.fail(key)
		return pairingFailureText
	}
	if p == nil {
		pairFailures.fail(key)
		return pairingFailureText
	}

	agentID, err := newAgentID()
	if err != nil {
		log.Printf("generate agent id: %v", err)
		return pairingFailureText
	}
	token, err := newAgentToken()
	if err != nil {
		log.Printf("generate agent token: %v", err)
		return pairingFailureText
	}

	agent := Agent{
		ID:        agentID,
		Name:      p.Name,
		Platform:  p.Platform,
		Scopes:    append([]string(nil), defaultScopes...),
		ChatIDs:   []int64{chatID},
		CreatedAt: time.Now().UTC(),
	}
	if strings.TrimSpace(agent.Name) == "" {
		agent.Name = "agent"
	}
	if err := store.approvePairing(ctx, p, agent, token); err != nil {
		log.Printf("approve pairing for agent %s: %v", agentID, err)
		pairFailures.fail(key)
		return pairingFailureText
	}

	pairFailures.reset(key)
	log.Printf("paired agent %s with chat %d", agentID, chatID)
	return fmt.Sprintf("✅ Paired \"%s\" (agent %s). This chat can now receive its messages.",
		agent.Name, agent.ID)
}

// agentsReply lists the agents paired with one chat.
func agentsReply(ctx context.Context, chatID int64) string {
	agents, err := store.listAgents(ctx)
	if err != nil {
		log.Printf("list agents for chat %d: %v", chatID, err)
		return "Could not list agents right now."
	}

	lines := []string{}
	for _, a := range agents {
		if !a.hasChat(chatID) {
			continue
		}
		status := ""
		if a.Revoked {
			status = " (revoked)"
		}
		lines = append(lines, fmt.Sprintf("%s %s%s - created %s",
			a.ID, a.Name, status, a.CreatedAt.Format("2006-01-02")))
	}
	if len(lines) == 0 {
		return "No agents are paired with this chat. Use /pair CODE to pair one."
	}
	return "Agents paired with this chat:\n" + strings.Join(lines, "\n")
}

// revokeReply revokes an agent that is paired with the requesting chat.
func revokeReply(ctx context.Context, chatID int64, arg string) string {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return "Usage: /revoke <agent-id-prefix|name>"
	}

	agents, err := store.listAgents(ctx)
	if err != nil {
		log.Printf("list agents for revoke in chat %d: %v", chatID, err)
		return "Could not revoke that agent right now."
	}
	match := findAgentForChat(agents, chatID, arg)
	if match == nil {
		return "No matching agent for this chat."
	}
	if match.Revoked {
		return "That agent is already revoked."
	}

	revoked, err := store.revokeAgent(ctx, match.ID)
	if err != nil {
		log.Printf("revoke agent %s from chat %d: %v", match.ID, chatID, err)
		return "Could not revoke that agent right now."
	}
	if revoked == 0 {
		return "That agent is already revoked."
	}
	log.Printf("revoked agent %s from chat %d", match.ID, chatID)
	return fmt.Sprintf("✅ Revoked agent \"%s\" (%s).", match.Name, match.ID)
}

// findAgentForChat matches an agent paired with chatID by exact name or by ID
// prefix.
func findAgentForChat(agents []Agent, chatID int64, query string) *Agent {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	for i := range agents {
		agent := &agents[i]
		if !agent.hasChat(chatID) {
			continue
		}
		if strings.EqualFold(agent.Name, query) ||
			strings.HasPrefix(strings.ToLower(agent.ID), strings.ToLower(query)) {
			return agent
		}
	}
	return nil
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

// callTelegram invokes a Telegram Bot API method with a JSON payload. The bot
// token is part of the URL, so the URL is never logged. A 429 response is
// retried once after the server-provided delay.
func callTelegram(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode %s payload: %w", method, err)
	}
	return callTelegramBody(ctx, method, "application/json", body)
}

// callTelegramBody posts an already-encoded request body to a Telegram Bot API
// method, retrying once after a 429 as callTelegram does. The body is re-read
// from memory for each attempt so multipart uploads can be retried too.
func callTelegramBody(ctx context.Context, method, contentType string, body []byte) (json.RawMessage, error) {
	if botToken == "" {
		return nil, errors.New("TELEGRAM_BOT_TOKEN is not configured")
	}

	endpoint := telegramAPIBase + "/bot" + botToken + "/" + method
	client := &http.Client{Timeout: 15 * time.Second}

	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("build telegram %s request: %w", method, sanitizeTransportError(err))
		}
		req.Header.Set("Content-Type", contentType)

		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("call telegram %s: %w", method, sanitizeTransportError(err))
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

// sanitizeTransportError strips the request URL from transport errors so the
// bot token embedded in the Telegram API URL is never exposed in logs.
func sanitizeTransportError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if urlErr.Err != nil {
			return urlErr.Err
		}
		return errors.New("telegram request failed")
	}
	return err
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

// decodeSendJSON is decodeJSON for /send, which accepts a larger body so base64
// image data up to 10 MiB fits. Use http.MaxBytesReader so oversized requests
// are rejected cleanly with a 400 instead of a confusing EOF.
func decodeSendJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	defer r.Body.Close()
	r.Body = http.MaxBytesReader(w, r.Body, maxSendBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return fmt.Errorf("request body is too large (max %d bytes)", maxSendBodyBytes)
		}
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
