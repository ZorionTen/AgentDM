// Firestore-backed store for the chats that have messaged the bot. It uses the
// Firestore REST API directly so the function stays dependency-free; Cloud Run
// provides credentials through the metadata server.
package function

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Client is a chat that has interacted with the bot.
type Client struct {
	ChatID    int64     `json:"chat_id"`
	Type      string    `json:"type,omitempty"`
	Username  string    `json:"username,omitempty"`
	FirstName string    `json:"first_name,omitempty"`
	Title     string    `json:"title,omitempty"`
	LastSeen  time.Time `json:"last_seen"`
}

type clientStore struct {
	projectID  string
	databaseID string
	baseURL    string
	emulator   bool
	http       *http.Client

	mu          sync.Mutex
	token       string
	tokenExpiry time.Time

	projectMu sync.Mutex
}

func newClientStore() *clientStore {
	projectID := firstNonEmpty(
		os.Getenv("GOOGLE_CLOUD_PROJECT"),
		os.Getenv("GCLOUD_PROJECT"),
		os.Getenv("GCP_PROJECT"),
	)

	s := &clientStore{
		projectID:  projectID,
		databaseID: firstNonEmpty(os.Getenv("FIRESTORE_DATABASE"), "agentdm"),
		http:       &http.Client{Timeout: 15 * time.Second},
	}
	if host := os.Getenv("FIRESTORE_EMULATOR_HOST"); host != "" {
		s.emulator = true
		s.baseURL = "http://" + host + "/v1"
		if s.projectID == "" {
			s.projectID = "demo-agentdm"
		}
		s.databaseID = firstNonEmpty(os.Getenv("FIRESTORE_DATABASE"), "(default)")
	} else {
		s.baseURL = "https://firestore.googleapis.com/v1"
	}
	return s
}

var store = newClientStore()

func firestoreDocPath(projectID, databaseID string, chatID int64) string {
	return fmt.Sprintf("projects/%s/databases/%s/documents/clients/%d", projectID, databaseID, chatID)
}

// project resolves the project ID from the environment or, when unset, from the
// metadata server. Cloud Run does not always inject GOOGLE_CLOUD_PROJECT.
func (s *clientStore) project(ctx context.Context) (string, error) {
	s.projectMu.Lock()
	defer s.projectMu.Unlock()

	if s.projectID != "" {
		return s.projectID, nil
	}
	if s.emulator {
		s.projectID = "demo-agentdm"
		return s.projectID, nil
	}

	host := os.Getenv("GCE_METADATA_HOST")
	if host == "" {
		host = "metadata.google.internal"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://"+host+"/computeMetadata/v1/project/project-id", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Metadata-Flavor", "Google")

	resp, err := s.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("metadata project-id: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256))
	if err != nil {
		return "", fmt.Errorf("read metadata project-id: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("metadata project-id: HTTP %d", resp.StatusCode)
	}
	id := strings.TrimSpace(string(raw))
	if id == "" {
		return "", errors.New("metadata server returned an empty project ID")
	}
	s.projectID = id
	return id, nil
}

// record creates or updates the client document for a chat.
func (s *clientStore) record(ctx context.Context, chat Chat) error {
	projectID, err := s.project(ctx)
	if err != nil {
		return err
	}

	fields := map[string]any{
		"chat_id":    integerValue(chat.ID),
		"type":       stringValue(chat.Type),
		"username":   stringValue(chat.Username),
		"first_name": stringValue(chat.FirstName),
		"title":      stringValue(chat.Title),
		"last_seen":  timestampValue(time.Now().UTC()),
	}
	body, err := json.Marshal(map[string]any{"fields": fields})
	if err != nil {
		return err
	}

	q := url.Values{}
	for _, f := range []string{"chat_id", "type", "username", "first_name", "title", "last_seen"} {
		q.Add("updateMask.fieldPaths", f)
	}
	endpoint := fmt.Sprintf("%s/%s?%s", s.baseURL, firestoreDocPath(projectID, s.databaseID, chat.ID), q.Encode())
	return s.do(ctx, http.MethodPatch, endpoint, body, nil)
}

// list returns every known client, following pagination.
func (s *clientStore) list(ctx context.Context) ([]Client, error) {
	projectID, err := s.project(ctx)
	if err != nil {
		return nil, err
	}

	clients := []Client{}
	pageToken := ""
	for {
		q := url.Values{}
		q.Set("pageSize", "300")
		if pageToken != "" {
			q.Set("pageToken", pageToken)
		}

		var resp struct {
			Documents     []firestoreDocument `json:"documents"`
			NextPageToken string              `json:"nextPageToken"`
		}
		endpoint := fmt.Sprintf("%s/projects/%s/databases/%s/documents/clients?%s",
			s.baseURL, projectID, s.databaseID, q.Encode())
		if err := s.do(ctx, http.MethodGet, endpoint, nil, &resp); err != nil {
			return nil, err
		}
		for _, doc := range resp.Documents {
			clients = append(clients, doc.client())
		}
		if resp.NextPageToken == "" {
			break
		}
		pageToken = resp.NextPageToken
	}
	return clients, nil
}

func (s *clientStore) do(ctx context.Context, method, endpoint string, body []byte, out any) error {
	raw, _, err := s.request(ctx, method, endpoint, body)
	if err != nil {
		return err
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode firestore response: %w", err)
		}
	}
	return nil
}

// request performs a Firestore REST call and returns the raw response body and
// HTTP status. Non-2xx responses are errors and leave the body empty.
func (s *clientStore) request(ctx context.Context, method, endpoint string, body []byte) ([]byte, int, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if !s.emulator {
		token, err := s.accessToken(ctx)
		if err != nil {
			return nil, 0, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := s.http.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("firestore request: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("read firestore response: %w", err)
	}
	if resp.StatusCode >= 300 {
		return nil, resp.StatusCode, fmt.Errorf("firestore %s %s: HTTP %d: %s",
			method, endpoint, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return raw, resp.StatusCode, nil
}

func (s *clientStore) accessToken(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.token != "" && time.Now().Before(s.tokenExpiry.Add(-2*time.Minute)) {
		return s.token, nil
	}

	host := os.Getenv("GCE_METADATA_HOST")
	if host == "" {
		host = "metadata.google.internal"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://"+host+"/computeMetadata/v1/instance/service-accounts/default/token", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Metadata-Flavor", "Google")

	resp, err := s.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("metadata token: %w", err)
	}
	defer resp.Body.Close()

	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&tok); err != nil {
		return "", fmt.Errorf("decode metadata token: %w", err)
	}
	if tok.AccessToken == "" {
		return "", errors.New("metadata server returned an empty access token")
	}

	s.token = tok.AccessToken
	s.tokenExpiry = time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second)
	return s.token, nil
}

type firestoreDocument struct {
	Name       string                    `json:"name"`
	Fields     map[string]firestoreValue `json:"fields"`
	UpdateTime string                    `json:"updateTime"`
}

type firestoreValue struct {
	StringValue    *string         `json:"stringValue"`
	IntegerValue   *string         `json:"integerValue"`
	TimestampValue *string         `json:"timestampValue"`
	BooleanValue   *bool           `json:"booleanValue"`
	ArrayValue     *firestoreArray `json:"arrayValue"`
}

// firestoreArray is the array representation used by the Firestore REST API.
type firestoreArray struct {
	Values []firestoreValue `json:"values"`
}

func (d firestoreDocument) client() Client {
	c := Client{}

	if v, ok := d.Fields["chat_id"]; ok && v.IntegerValue != nil {
		c.ChatID, _ = strconv.ParseInt(*v.IntegerValue, 10, 64)
	}
	if c.ChatID == 0 {
		// Fall back to the document ID, which is the chat ID.
		if i := strings.LastIndex(d.Name, "/"); i >= 0 {
			c.ChatID, _ = strconv.ParseInt(d.Name[i+1:], 10, 64)
		}
	}
	if v, ok := d.Fields["type"]; ok && v.StringValue != nil {
		c.Type = *v.StringValue
	}
	if v, ok := d.Fields["username"]; ok && v.StringValue != nil {
		c.Username = *v.StringValue
	}
	if v, ok := d.Fields["first_name"]; ok && v.StringValue != nil {
		c.FirstName = *v.StringValue
	}
	if v, ok := d.Fields["title"]; ok && v.StringValue != nil {
		c.Title = *v.StringValue
	}
	if v, ok := d.Fields["last_seen"]; ok && v.TimestampValue != nil {
		if t, err := time.Parse(time.RFC3339, *v.TimestampValue); err == nil {
			c.LastSeen = t
		}
	}
	return c
}

func integerValue(v int64) map[string]string {
	return map[string]string{"integerValue": strconv.FormatInt(v, 10)}
}

func stringValue(v string) map[string]string {
	return map[string]string{"stringValue": v}
}

func timestampValue(t time.Time) map[string]string {
	return map[string]string{"timestampValue": t.Format(time.RFC3339Nano)}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
