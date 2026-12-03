// Package function implements the AgentDM outbound queue: messages published to
// the agentdm-events topic are delivered through the Telegram Bot API.
package function

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/GoogleCloudPlatform/functions-framework-go/functions"
	"github.com/cloudevents/sdk-go/v2/event"
)

const (
	telegramAPIBase = "https://api.telegram.org"
	maxTextRunes    = 4096
)

var botToken = os.Getenv("TELEGRAM_BOT_TOKEN")

func init() {
	functions.CloudEvent("AgentDMPubSub", handlePubSub)
}

// MessagePublishedData matches the CloudEvent payload for Pub/Sub messages.
type MessagePublishedData struct {
	Message      PubSubMessage `json:"message"`
	Subscription string        `json:"subscription"`
}

type PubSubMessage struct {
	Data        []byte            `json:"data"`
	Attributes  map[string]string `json:"attributes"`
	MessageID   string            `json:"messageId"`
	PublishTime string            `json:"publishTime"`
}

// OutboundMessage is the JSON body accepted on the topic:
//
//	{"chat_id": 123456789, "text": "hello"}
type OutboundMessage struct {
	ChatID              int64  `json:"chat_id"`
	Text                string `json:"text"`
	ReplyToMessageID    int64  `json:"reply_to_message_id,omitempty"`
	DisableNotification bool   `json:"disable_notification,omitempty"`
}

func (m OutboundMessage) validate() error {
	if m.ChatID == 0 {
		return errors.New("chat_id is required")
	}
	if strings.TrimSpace(m.Text) == "" {
		return errors.New("text is required")
	}
	if utf8.RuneCountInString(m.Text) > maxTextRunes {
		return fmt.Errorf("text is longer than Telegram's %d character limit", maxTextRunes)
	}
	return nil
}

func handlePubSub(ctx context.Context, e event.Event) error {
	var published MessagePublishedData
	if err := e.DataAs(&published); err != nil {
		return fmt.Errorf("parse Pub/Sub envelope: %w", err)
	}

	var out OutboundMessage
	if err := json.Unmarshal(published.Message.Data, &out); err != nil {
		return fmt.Errorf("decode outbound message: %w", err)
	}
	if err := out.validate(); err != nil {
		return err
	}
	if err := out.send(ctx); err != nil {
		return err
	}

	log.Printf("sent message to chat %d (pubsub message %s)", out.ChatID, published.Message.MessageID)
	return nil
}

func (m OutboundMessage) send(ctx context.Context) error {
	_, err := callTelegram(ctx, "sendMessage", m)
	return err
}

type telegramEnvelope struct {
	OK          bool            `json:"ok"`
	Description string          `json:"description"`
	ErrorCode   int             `json:"error_code"`
	Result      json.RawMessage `json:"result"`
}

func callTelegram(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	if botToken == "" {
		return nil, errors.New("TELEGRAM_BOT_TOKEN is not configured")
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode %s payload: %w", method, err)
	}

	url := telegramAPIBase + "/bot" + botToken + "/" + method
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call telegram %s: %w", method, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return nil, fmt.Errorf("read telegram response: %w", err)
	}
	var env telegramEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("decode telegram response (HTTP %d): %w", resp.StatusCode, err)
	}
	if !env.OK {
		return nil, fmt.Errorf("telegram %s failed: %d %s", method, env.ErrorCode, env.Description)
	}
	return env.Result, nil
}
