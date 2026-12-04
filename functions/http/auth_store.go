// Firestore REST persistence for agent pairings and agent tokens. It reuses the
// client store's credentials and database selection so agents live next to the
// chats they are paired with.
package function

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	pairingsCollection = "pairings"
	agentsCollection   = "agents"
)

// pairing is the short-lived device-authorization document. The plaintext token
// is stored until the agent polls for it, then the document is deleted.
type pairing struct {
	DeviceHash string    `json:"-"`
	UserCode   string    `json:"user_code"`
	Status     string    `json:"status"`
	Name       string    `json:"name"`
	Platform   string    `json:"platform"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	ChatID     int64     `json:"chat_id"`
	AgentID    string    `json:"agent_id"`
	Token      string    `json:"-"`

	// UpdateTime is the Firestore precondition token captured when the pairing
	// was read, so approval fails if another /pair claimed it in the meantime.
	UpdateTime string `json:"-"`
}

func (s *clientStore) documentPath(projectID, collection, id string) string {
	return fmt.Sprintf("projects/%s/databases/%s/documents/%s/%s",
		projectID, s.databaseID, collection, id)
}

// createPairing writes a new pending pairing document keyed by the device-code
// hash.
func (s *clientStore) createPairing(ctx context.Context, p *pairing) error {
	if p.DeviceHash == "" {
		return errors.New("pairing device hash is required")
	}
	projectID, err := s.project(ctx)
	if err != nil {
		return err
	}

	fields := map[string]any{
		"user_code":  stringValue(p.UserCode),
		"status":     stringValue(p.Status),
		"name":       stringValue(p.Name),
		"platform":   stringValue(p.Platform),
		"created_at": timestampValue(p.CreatedAt),
		"expires_at": timestampValue(p.ExpiresAt),
		"chat_id":    integerValue(p.ChatID),
		"agent_id":   stringValue(p.AgentID),
		"token":      stringValue(p.Token),
	}
	body, err := json.Marshal(map[string]any{"fields": fields})
	if err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/%s", s.baseURL,
		s.documentPath(projectID, pairingsCollection, p.DeviceHash))
	return s.do(ctx, http.MethodPatch, endpoint, body, nil)
}

// pairingByDeviceHash loads a pairing by the SHA-256 hash of its device code.
// It returns (nil, nil) when the pairing does not exist.
func (s *clientStore) pairingByDeviceHash(ctx context.Context, deviceHash string) (*pairing, error) {
	if deviceHash == "" {
		return nil, nil
	}
	projectID, err := s.project(ctx)
	if err != nil {
		return nil, err
	}
	doc, err := s.getDocument(ctx, s.documentPath(projectID, pairingsCollection, deviceHash))
	if err != nil || doc == nil {
		return nil, err
	}
	p := doc.pairing()
	p.DeviceHash = deviceHash
	p.UpdateTime = doc.UpdateTime
	return &p, nil
}

// pendingPairingByUserCode finds a pending, unexpired pairing by its user code.
func (s *clientStore) pendingPairingByUserCode(ctx context.Context, userCode string) (*pairing, error) {
	if userCode == "" {
		return nil, nil
	}
	projectID, err := s.project(ctx)
	if err != nil {
		return nil, err
	}

	body, err := json.Marshal(map[string]any{
		"structuredQuery": map[string]any{
			"from": []any{map[string]any{"collectionId": pairingsCollection}},
			"where": map[string]any{
				"fieldFilter": map[string]any{
					"field": map[string]any{"fieldPath": "user_code"},
					"op":    "EQUAL",
					"value": stringValue(userCode),
				},
			},
			"limit": 5,
		},
	})
	if err != nil {
		return nil, err
	}

	var rows []struct {
		Document *firestoreDocument `json:"document"`
	}
	endpoint := fmt.Sprintf("%s/projects/%s/databases/%s/documents:runQuery",
		s.baseURL, projectID, s.databaseID)
	if err := s.do(ctx, http.MethodPost, endpoint, body, &rows); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	for _, row := range rows {
		if row.Document == nil {
			continue
		}
		p := row.Document.pairing()
		p.DeviceHash = lastPathSegment(row.Document.Name)
		p.UpdateTime = row.Document.UpdateTime
		if p.Status != pairingStatusPending {
			continue
		}
		if !p.ExpiresAt.IsZero() && now.After(p.ExpiresAt) {
			continue
		}
		return &p, nil
	}
	return nil, nil
}

// approvePairing creates the agent and links the pairing to it. The agent is
// written first so an approved pairing never points at a missing agent, and the
// pairing update is guarded by its UpdateTime so a concurrent second approval
// cannot silently replace which chat (and token) wins.
func (s *clientStore) approvePairing(ctx context.Context, p *pairing, a Agent, token string) error {
	if p.DeviceHash == "" {
		return errors.New("pairing device hash is required")
	}
	if len(a.ChatIDs) == 0 {
		return errors.New("agent chat_ids are required")
	}
	if p.UpdateTime == "" {
		return errors.New("pairing precondition is missing")
	}
	if err := s.createAgent(ctx, a, hashToken(token)); err != nil {
		return err
	}

	projectID, err := s.project(ctx)
	if err != nil {
		return err
	}
	fields := map[string]any{
		"status":   stringValue(pairingStatusApproved),
		"chat_id":  integerValue(a.ChatIDs[0]),
		"agent_id": stringValue(a.ID),
		"token":    stringValue(token),
	}
	body, err := json.Marshal(map[string]any{"fields": fields})
	if err != nil {
		return err
	}

	q := approvalPrecondition(p.UpdateTime)
	for _, f := range []string{"status", "chat_id", "agent_id", "token"} {
		q.Add("updateMask.fieldPaths", f)
	}
	endpoint := fmt.Sprintf("%s/%s?%s", s.baseURL,
		s.documentPath(projectID, pairingsCollection, p.DeviceHash), q.Encode())
	if err := s.do(ctx, http.MethodPatch, endpoint, body, nil); err != nil {
		// The precondition failed (another approval won, or the pairing was
		// deleted). The agent created above can never be reached, so revoke it.
		if _, revokeErr := s.revokeAgent(ctx, a.ID); revokeErr != nil {
			log.Printf("roll back agent %s after failed approval: %v", a.ID, revokeErr)
		}
		return err
	}
	return nil
}

// approvalPrecondition guards the pairing update with the updateTime read
// earlier. updateTime and exists are a protobuf oneof, so only one may be sent;
// updateTime already implies the document must exist.
func approvalPrecondition(updateTime string) url.Values {
	q := url.Values{}
	q.Set("currentDocument.updateTime", updateTime)
	return q
}

// deletePairing removes a consumed or expired pairing. A missing document is
// treated as already deleted.
func (s *clientStore) deletePairing(ctx context.Context, deviceHash string) error {
	if deviceHash == "" {
		return nil
	}
	projectID, err := s.project(ctx)
	if err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/%s", s.baseURL,
		s.documentPath(projectID, pairingsCollection, deviceHash))
	_, status, err := s.request(ctx, http.MethodDelete, endpoint, nil)
	if status == http.StatusNotFound {
		return nil
	}
	return err
}

// createAgent writes a new agent document with the hash of its token.
func (s *clientStore) createAgent(ctx context.Context, a Agent, tokenHash string) error {
	if a.ID == "" {
		return errors.New("agent id is required")
	}
	projectID, err := s.project(ctx)
	if err != nil {
		return err
	}

	fields := map[string]any{
		"agent_id":   stringValue(a.ID),
		"name":       stringValue(a.Name),
		"platform":   stringValue(a.Platform),
		"token_hash": stringValue(tokenHash),
		"scopes":     stringArrayValue(a.Scopes),
		"chat_ids":   integerArrayValue(a.ChatIDs),
		"created_at": timestampValue(a.CreatedAt),
		"revoked":    booleanValue(false),
	}
	if a.LastUsedAt != nil {
		fields["last_used_at"] = timestampValue(*a.LastUsedAt)
	}
	body, err := json.Marshal(map[string]any{"fields": fields})
	if err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/%s", s.baseURL,
		s.documentPath(projectID, agentsCollection, a.ID))
	return s.do(ctx, http.MethodPatch, endpoint, body, nil)
}

// agentByID loads an agent document by its ID.
func (s *clientStore) agentByID(ctx context.Context, agentID string) (*Agent, error) {
	if agentID == "" {
		return nil, nil
	}
	projectID, err := s.project(ctx)
	if err != nil {
		return nil, err
	}
	doc, err := s.getDocument(ctx, s.documentPath(projectID, agentsCollection, agentID))
	if err != nil || doc == nil {
		return nil, err
	}
	a := doc.agent()
	if a.ID == "" {
		a.ID = agentID
	}
	return &a, nil
}

// agentByTokenHash resolves a presented token to its agent. Revocation clears
// token_hash, so revoked agents stop matching.
func (s *clientStore) agentByTokenHash(ctx context.Context, tokenHash string) (*Agent, error) {
	if tokenHash == "" {
		return nil, nil
	}
	projectID, err := s.project(ctx)
	if err != nil {
		return nil, err
	}

	body, err := json.Marshal(map[string]any{
		"structuredQuery": map[string]any{
			"from": []any{map[string]any{"collectionId": agentsCollection}},
			"where": map[string]any{
				"fieldFilter": map[string]any{
					"field": map[string]any{"fieldPath": "token_hash"},
					"op":    "EQUAL",
					"value": stringValue(tokenHash),
				},
			},
			"limit": 1,
		},
	})
	if err != nil {
		return nil, err
	}

	var rows []struct {
		Document *firestoreDocument `json:"document"`
	}
	endpoint := fmt.Sprintf("%s/projects/%s/databases/%s/documents:runQuery",
		s.baseURL, projectID, s.databaseID)
	if err := s.do(ctx, http.MethodPost, endpoint, body, &rows); err != nil {
		return nil, err
	}
	for _, row := range rows {
		if row.Document == nil {
			continue
		}
		a := row.Document.agent()
		if a.Revoked || a.TokenHash == "" {
			continue
		}
		if a.ID == "" {
			a.ID = lastPathSegment(row.Document.Name)
		}
		return &a, nil
	}
	return nil, nil
}

// listAgents returns every agent, following pagination.
func (s *clientStore) listAgents(ctx context.Context) ([]Agent, error) {
	projectID, err := s.project(ctx)
	if err != nil {
		return nil, err
	}

	agents := []Agent{}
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
		endpoint := fmt.Sprintf("%s/projects/%s/databases/%s/documents/%s?%s",
			s.baseURL, projectID, s.databaseID, agentsCollection, q.Encode())
		if err := s.do(ctx, http.MethodGet, endpoint, nil, &resp); err != nil {
			return nil, err
		}
		for _, doc := range resp.Documents {
			a := doc.agent()
			if a.ID == "" {
				a.ID = lastPathSegment(doc.Name)
			}
			agents = append(agents, a)
		}
		if resp.NextPageToken == "" {
			break
		}
		pageToken = resp.NextPageToken
	}
	return agents, nil
}

// revokeAgent clears an agent's token and marks it revoked. It reports 0 when
// the agent is missing or was already revoked.
func (s *clientStore) revokeAgent(ctx context.Context, agentID string) (int, error) {
	if agentID == "" {
		return 0, errors.New("agent id is required")
	}
	projectID, err := s.project(ctx)
	if err != nil {
		return 0, err
	}
	path := s.documentPath(projectID, agentsCollection, agentID)
	doc, err := s.getDocument(ctx, path)
	if err != nil {
		return 0, err
	}
	if doc == nil {
		return 0, nil
	}
	if a := doc.agent(); a.Revoked && a.TokenHash == "" {
		return 0, nil
	}

	fields := map[string]any{
		"token_hash": stringValue(""),
		"revoked":    booleanValue(true),
		"revoked_at": timestampValue(time.Now().UTC()),
	}
	body, err := json.Marshal(map[string]any{"fields": fields})
	if err != nil {
		return 0, err
	}
	q := url.Values{}
	for _, f := range []string{"token_hash", "revoked", "revoked_at"} {
		q.Add("updateMask.fieldPaths", f)
	}
	q.Set("currentDocument.exists", "true")
	endpoint := fmt.Sprintf("%s/%s?%s", s.baseURL, path, q.Encode())
	if err := s.do(ctx, http.MethodPatch, endpoint, body, nil); err != nil {
		return 0, err
	}
	return 1, nil
}

// revokeAllAgents revokes every agent that still has a token.
func (s *clientStore) revokeAllAgents(ctx context.Context) (int, error) {
	agents, err := s.listAgents(ctx)
	if err != nil {
		return 0, err
	}
	revoked := 0
	for _, a := range agents {
		if a.Revoked && a.TokenHash == "" {
			continue
		}
		n, err := s.revokeAgent(ctx, a.ID)
		if err != nil {
			return revoked, err
		}
		revoked += n
	}
	return revoked, nil
}

// touchAgent records the last time an agent used its token. Missing documents
// are not created.
func (s *clientStore) touchAgent(ctx context.Context, agentID string) error {
	if agentID == "" {
		return nil
	}
	projectID, err := s.project(ctx)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{
		"fields": map[string]any{"last_used_at": timestampValue(time.Now().UTC())},
	})
	if err != nil {
		return err
	}
	q := url.Values{}
	q.Set("updateMask.fieldPaths", "last_used_at")
	q.Set("currentDocument.exists", "true")
	endpoint := fmt.Sprintf("%s/%s?%s", s.baseURL,
		s.documentPath(projectID, agentsCollection, agentID), q.Encode())
	return s.do(ctx, http.MethodPatch, endpoint, body, nil)
}

// getDocument loads a document and returns (nil, nil) when it does not exist.
func (s *clientStore) getDocument(ctx context.Context, path string) (*firestoreDocument, error) {
	endpoint := fmt.Sprintf("%s/%s", s.baseURL, path)
	raw, status, err := s.request(ctx, http.MethodGet, endpoint, nil)
	if status == http.StatusNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc firestoreDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("decode firestore document: %w", err)
	}
	return &doc, nil
}

// agent converts a Firestore document into an Agent.
func (d firestoreDocument) agent() Agent {
	a := Agent{}
	if v, ok := d.Fields["agent_id"]; ok && v.StringValue != nil {
		a.ID = *v.StringValue
	}
	if v, ok := d.Fields["name"]; ok && v.StringValue != nil {
		a.Name = *v.StringValue
	}
	if v, ok := d.Fields["platform"]; ok && v.StringValue != nil {
		a.Platform = *v.StringValue
	}
	if v, ok := d.Fields["token_hash"]; ok && v.StringValue != nil {
		a.TokenHash = *v.StringValue
	}
	if v, ok := d.Fields["scopes"]; ok {
		a.Scopes = v.stringArray()
	}
	if v, ok := d.Fields["chat_ids"]; ok {
		a.ChatIDs = v.integerArray()
	}
	if v, ok := d.Fields["created_at"]; ok && v.TimestampValue != nil {
		if t, err := time.Parse(time.RFC3339, *v.TimestampValue); err == nil {
			a.CreatedAt = t
		}
	}
	if v, ok := d.Fields["last_used_at"]; ok && v.TimestampValue != nil {
		if t, err := time.Parse(time.RFC3339, *v.TimestampValue); err == nil {
			a.LastUsedAt = &t
		}
	}
	if v, ok := d.Fields["revoked"]; ok && v.BooleanValue != nil {
		a.Revoked = *v.BooleanValue
	}
	if a.Scopes == nil {
		a.Scopes = []string{}
	}
	if a.ChatIDs == nil {
		a.ChatIDs = []int64{}
	}
	return a
}

// pairing converts a Firestore document into a pairing.
func (d firestoreDocument) pairing() pairing {
	p := pairing{}
	if v, ok := d.Fields["user_code"]; ok && v.StringValue != nil {
		p.UserCode = *v.StringValue
	}
	if v, ok := d.Fields["status"]; ok && v.StringValue != nil {
		p.Status = *v.StringValue
	}
	if v, ok := d.Fields["name"]; ok && v.StringValue != nil {
		p.Name = *v.StringValue
	}
	if v, ok := d.Fields["platform"]; ok && v.StringValue != nil {
		p.Platform = *v.StringValue
	}
	if v, ok := d.Fields["created_at"]; ok && v.TimestampValue != nil {
		if t, err := time.Parse(time.RFC3339, *v.TimestampValue); err == nil {
			p.CreatedAt = t
		}
	}
	if v, ok := d.Fields["expires_at"]; ok && v.TimestampValue != nil {
		if t, err := time.Parse(time.RFC3339, *v.TimestampValue); err == nil {
			p.ExpiresAt = t
		}
	}
	if v, ok := d.Fields["chat_id"]; ok && v.IntegerValue != nil {
		p.ChatID, _ = strconv.ParseInt(*v.IntegerValue, 10, 64)
	}
	if v, ok := d.Fields["agent_id"]; ok && v.StringValue != nil {
		p.AgentID = *v.StringValue
	}
	if v, ok := d.Fields["token"]; ok && v.StringValue != nil {
		p.Token = *v.StringValue
	}
	return p
}

// stringArray returns the string elements of a Firestore array value.
func (v firestoreValue) stringArray() []string {
	if v.ArrayValue == nil {
		return nil
	}
	out := make([]string, 0, len(v.ArrayValue.Values))
	for _, item := range v.ArrayValue.Values {
		if item.StringValue != nil {
			out = append(out, *item.StringValue)
		}
	}
	return out
}

// integerArray returns the integer elements of a Firestore array value.
func (v firestoreValue) integerArray() []int64 {
	if v.ArrayValue == nil {
		return nil
	}
	out := make([]int64, 0, len(v.ArrayValue.Values))
	for _, item := range v.ArrayValue.Values {
		if item.IntegerValue == nil {
			continue
		}
		n, err := strconv.ParseInt(*item.IntegerValue, 10, 64)
		if err != nil {
			continue
		}
		out = append(out, n)
	}
	return out
}

func stringArrayValue(values []string) map[string]any {
	items := make([]map[string]string, 0, len(values))
	for _, v := range values {
		items = append(items, stringValue(v))
	}
	return map[string]any{"arrayValue": map[string]any{"values": items}}
}

func integerArrayValue(values []int64) map[string]any {
	items := make([]map[string]string, 0, len(values))
	for _, v := range values {
		items = append(items, integerValue(v))
	}
	return map[string]any{"arrayValue": map[string]any{"values": items}}
}

func booleanValue(v bool) map[string]any {
	return map[string]any{"booleanValue": v}
}

func lastPathSegment(name string) string {
	if i := strings.LastIndex(name, "/"); i >= 0 {
		return name[i+1:]
	}
	return name
}
