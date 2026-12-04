package function

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNewAgentToken(t *testing.T) {
	token, err := newAgentToken()
	if err != nil {
		t.Fatalf("newAgentToken: %v", err)
	}
	if !strings.HasPrefix(token, agentTokenPrefix) {
		t.Fatalf("token %q does not start with %q", token, agentTokenPrefix)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(token, agentTokenPrefix))
	if err != nil {
		t.Fatalf("token is not base64url: %v", err)
	}
	if len(raw) != 32 {
		t.Fatalf("token entropy = %d bytes, want 32", len(raw))
	}

	sum := sha256.Sum256([]byte(token))
	if got, want := hashToken(token), hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("hashToken = %q, want %q", got, want)
	}
	if len(hashToken(token)) != 64 {
		t.Fatalf("token hash is not 64 hex chars")
	}

	other, err := newAgentToken()
	if err != nil {
		t.Fatalf("newAgentToken: %v", err)
	}
	if other == token {
		t.Fatal("two generated tokens were identical")
	}
}

func TestNewDeviceCode(t *testing.T) {
	code, err := newDeviceCode()
	if err != nil {
		t.Fatalf("newDeviceCode: %v", err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(code)
	if err != nil {
		t.Fatalf("device code is not base64url: %v", err)
	}
	if len(raw) != 32 {
		t.Fatalf("device code entropy = %d bytes, want 32", len(raw))
	}
	if strings.ContainsAny(code, "+/=") {
		t.Fatalf("device code %q contains non-url-safe characters", code)
	}
}

func TestNewUserCode(t *testing.T) {
	for i := 0; i < 50; i++ {
		code, err := newUserCode()
		if err != nil {
			t.Fatalf("newUserCode: %v", err)
		}
		if len(code) != userCodeLength {
			t.Fatalf("user code %q length = %d, want %d", code, len(code), userCodeLength)
		}
		for _, r := range code {
			if !strings.ContainsRune(userCodeAlphabet, r) {
				t.Fatalf("user code %q contains %q outside the alphabet", code, r)
			}
		}
		if got := formatUserCode(code); len(got) != 9 || got[4] != '-' {
			t.Fatalf("formatUserCode(%q) = %q, want XXXX-XXXX", code, got)
		}
	}
}

func TestNewAgentID(t *testing.T) {
	id, err := newAgentID()
	if err != nil {
		t.Fatalf("newAgentID: %v", err)
	}
	if len(id) != 16 {
		t.Fatalf("agent id %q length = %d, want 16", id, len(id))
	}
	if _, err := hex.DecodeString(id); err != nil {
		t.Fatalf("agent id %q is not hex: %v", id, err)
	}
	if strings.ToLower(id) != id {
		t.Fatalf("agent id %q is not lowercase", id)
	}
}

func TestNormalizeUserCode(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"ABCD-EFGH", "ABCDEFGH"},
		{"abcd-efgh", "ABCDEFGH"},
		{"abcd efgh", "ABCDEFGH"},
		{"abcd_efgh", "ABCDEFGH"},
		{" ab-cd-ef-gh ", "ABCDEFGH"},
		{"ABCDEFGH", "ABCDEFGH"},
		{"a.b/c", "ABC"},
		{"", ""},
	}
	for _, tt := range tests {
		if got := normalizeUserCode(tt.in); got != tt.want {
			t.Errorf("normalizeUserCode(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestFormatUserCode(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"ABCDEFGH", "ABCD-EFGH"},
		{"abcd efgh", "ABCD-EFGH"},
		{"ABC", "ABC"},
		{"", ""},
	}
	for _, tt := range tests {
		if got := formatUserCode(tt.in); got != tt.want {
			t.Errorf("formatUserCode(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestRateLimiterAllow(t *testing.T) {
	clock := time.Unix(1700000000, 0)
	l := newRateLimiter(10, time.Hour, 100)
	l.now = func() time.Time { return clock }

	for i := 0; i < 10; i++ {
		if !l.allow("1.2.3.4") {
			t.Fatalf("request %d should be allowed", i+1)
		}
	}
	if l.allow("1.2.3.4") {
		t.Fatal("11th request should be rate limited")
	}
	if !l.allow("5.6.7.8") {
		t.Fatal("a different IP should still be allowed")
	}

	clock = clock.Add(time.Hour + time.Second)
	if !l.allow("1.2.3.4") {
		t.Fatal("request after the window should be allowed")
	}
}

func TestRateLimiterBounded(t *testing.T) {
	clock := time.Unix(1700000000, 0)
	l := newRateLimiter(1000, time.Hour, 3)
	l.now = func() time.Time { return clock }

	for _, key := range []string{"a", "b", "c", "d", "e"} {
		if !l.allow(key) {
			t.Fatalf("allow(%q) unexpectedly false", key)
		}
	}
	if got := len(l.entries); got > 3 {
		t.Fatalf("limiter kept %d entries, want <= 3", got)
	}
}

func TestRateLimiterFailures(t *testing.T) {
	clock := time.Unix(1700000000, 0)
	l := newRateLimiter(2, time.Minute, 10)
	l.now = func() time.Time { return clock }

	if l.exceeded("chat") {
		t.Fatal("fresh key should not be exceeded")
	}
	l.fail("chat")
	if l.exceeded("chat") {
		t.Fatal("one failure should not exceed a limit of two")
	}
	l.fail("chat")
	if !l.exceeded("chat") {
		t.Fatal("two failures should exceed a limit of two")
	}

	l.reset("chat")
	if l.exceeded("chat") {
		t.Fatal("reset should clear failures")
	}

	l.fail("chat")
	l.fail("chat")
	clock = clock.Add(time.Minute + time.Second)
	if l.exceeded("chat") {
		t.Fatal("failures should expire with the window")
	}
}

func TestAuthorizeSend(t *testing.T) {
	agent := &Agent{ID: "1a2b3c4d5e6f7a8b", ChatIDs: []int64{123, -456}, Scopes: []string{scopeSend, scopeClients}}
	noSendScope := &Agent{ID: "0a0b0c0d0e0f1a2b", ChatIDs: []int64{123}}
	admin := principal{Admin: true}
	paired := principal{Agent: agent}

	tests := []struct {
		name      string
		p         principal
		target    chatTarget
		wantOK    bool
		wantCode  int
		wantError string
	}{
		{"admin single chat", admin, chatTarget{ID: 1}, true, 0, ""},
		{"admin broadcast", admin, chatTarget{All: true}, true, 0, ""},
		{"agent paired chat", paired, chatTarget{ID: 123}, true, 0, ""},
		{"agent paired negative chat", paired, chatTarget{ID: -456}, true, 0, ""},
		{"agent unpaired chat", paired, chatTarget{ID: 999}, false, http.StatusForbidden, "agent is not paired with this chat"},
		{"agent broadcast", paired, chatTarget{All: true}, false, http.StatusForbidden, "broadcast requires the admin token"},
		{"agent missing send scope", principal{Agent: noSendScope}, chatTarget{ID: 123}, false, http.StatusForbidden, "token is not allowed to send messages"},
		{"missing chat", paired, chatTarget{}, false, http.StatusBadRequest, `chat_id is required (number or "all")`},
		{"admin missing chat", admin, chatTarget{}, false, http.StatusBadRequest, `chat_id is required (number or "all")`},
		{"anonymous chat", principal{}, chatTarget{ID: 123}, false, http.StatusUnauthorized, "invalid or missing token"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, msg, ok := authorizeSend(tt.p, tt.target)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if ok {
				return
			}
			if code != tt.wantCode {
				t.Fatalf("status = %d, want %d", code, tt.wantCode)
			}
			if msg != tt.wantError {
				t.Fatalf("message = %q, want %q", msg, tt.wantError)
			}
		})
	}
}

func TestApprovalPrecondition(t *testing.T) {
	q := approvalPrecondition("2026-12-04T16:53:29.951348Z")
	if got := q.Get("currentDocument.updateTime"); got != "2026-12-04T16:53:29.951348Z" {
		t.Fatalf("updateTime = %q", got)
	}
	// Firestore treats updateTime and exists as a oneof; sending both is a 400.
	if got := q.Get("currentDocument.exists"); got != "" {
		t.Fatalf("exists must not be set together with updateTime, got %q", got)
	}
}

func TestFilterClients(t *testing.T) {
	clients := []Client{{ChatID: 1}, {ChatID: 2}, {ChatID: 3}}
	got := filterClients(clients, []int64{3, 1})
	if len(got) != 2 {
		t.Fatalf("filtered %d clients, want 2", len(got))
	}
	if got[0].ChatID != 1 || got[1].ChatID != 3 {
		t.Fatalf("filtered clients = %+v, want chats 1 and 3 in order", got)
	}
	if got := filterClients(clients, nil); len(got) != 0 {
		t.Fatalf("empty chat list returned %d clients, want 0", len(got))
	}
}

func TestPairingCodeFromText(t *testing.T) {
	tests := []struct {
		text   string
		want   string
		wantOK bool
	}{
		{"/pair ABCD-EFGH", "ABCDEFGH", true},
		{"/pair abcd efgh", "ABCDEFGH", true},
		{"/pair@AgentDMBot ABCD-EFGH", "ABCDEFGH", true},
		{"/start pair_ABCDEFGH", "ABCDEFGH", true},
		{"/start pair-abcd-efgh", "ABCDEFGH", true},
		{"/start pair_abcd_efgh", "ABCDEFGH", true},
		{"/start", "", false},
		{"/start hello", "", false},
		{"/pair", "", false},
		{"/help", "", false},
		{"hello", "", false},
	}
	for _, tt := range tests {
		got, ok := pairingCodeFromText(tt.text)
		if ok != tt.wantOK || got != tt.want {
			t.Errorf("pairingCodeFromText(%q) = (%q, %v), want (%q, %v)",
				tt.text, got, ok, tt.want, tt.wantOK)
		}
	}
}

func TestFindAgentForChat(t *testing.T) {
	agents := []Agent{
		{ID: "1a2b3c4d5e6f7a8b", Name: "opencode", ChatIDs: []int64{1}},
		{ID: "ffff000011112222", Name: "other", ChatIDs: []int64{2}},
	}
	if got := findAgentForChat(agents, 1, "OPENCODE"); got == nil || got.ID != "1a2b3c4d5e6f7a8b" {
		t.Fatalf("name lookup = %+v, want the opencode agent", got)
	}
	if got := findAgentForChat(agents, 1, "1A2B"); got == nil || got.Name != "opencode" {
		t.Fatalf("id prefix lookup = %+v, want the opencode agent", got)
	}
	if got := findAgentForChat(agents, 1, "ffff"); got != nil {
		t.Fatalf("cross-chat lookup matched %+v", got)
	}
	if got := findAgentForChat(agents, 1, ""); got != nil {
		t.Fatalf("empty query matched %+v", got)
	}
}

func TestClientIP(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Forwarded-For", "1.2.3.4, 5.6.7.8")
	if got := clientIP(r); got != "5.6.7.8" {
		t.Fatalf("clientIP from XFF = %q, want the proxy-appended 5.6.7.8", got)
	}

	r = httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Forwarded-For", "   ")
	r.RemoteAddr = "9.9.9.9:1234"
	if got := clientIP(r); got != "9.9.9.9" {
		t.Fatalf("clientIP from RemoteAddr = %q, want 9.9.9.9", got)
	}
}

func TestUserCodeLookupFormatting(t *testing.T) {
	if got := formatUserCode(normalizeUserCode(" abcd-efgh ")); got != "ABCD-EFGH" {
		t.Fatalf("round trip through normalize/format = %q, want ABCD-EFGH", got)
	}
}

func TestAgentDocumentDecode(t *testing.T) {
	str := func(s string) *string { return &s }
	boolean := true
	created := "2026-12-04T10:00:00Z"
	lastUsed := "2026-12-04T11:30:00Z"

	doc := firestoreDocument{
		Name: "projects/p/databases/d/documents/agents/1a2b3c4d5e6f7a8b",
		Fields: map[string]firestoreValue{
			"agent_id":     {StringValue: str("1a2b3c4d5e6f7a8b")},
			"name":         {StringValue: str("opencode")},
			"platform":     {StringValue: str("linux")},
			"token_hash":   {StringValue: str("deadbeef")},
			"scopes":       {ArrayValue: &firestoreArray{Values: []firestoreValue{{StringValue: str("send")}, {StringValue: str("clients")}}}},
			"chat_ids":     {ArrayValue: &firestoreArray{Values: []firestoreValue{{IntegerValue: str("123")}, {IntegerValue: str("-456")}}}},
			"created_at":   {TimestampValue: &created},
			"last_used_at": {TimestampValue: &lastUsed},
			"revoked":      {BooleanValue: &boolean},
		},
	}

	a := doc.agent()
	if a.ID != "1a2b3c4d5e6f7a8b" || a.Name != "opencode" || a.Platform != "linux" {
		t.Fatalf("decoded identity = %+v", a)
	}
	if len(a.Scopes) != 2 || a.Scopes[0] != "send" || a.Scopes[1] != "clients" {
		t.Fatalf("decoded scopes = %v", a.Scopes)
	}
	if len(a.ChatIDs) != 2 || a.ChatIDs[0] != 123 || a.ChatIDs[1] != -456 {
		t.Fatalf("decoded chat_ids = %v", a.ChatIDs)
	}
	if !a.hasChat(123) || a.hasChat(999) {
		t.Fatalf("hasChat is wrong for %v", a.ChatIDs)
	}
	if a.CreatedAt.IsZero() || a.LastUsedAt == nil {
		t.Fatalf("timestamps not decoded: created=%v last_used=%v", a.CreatedAt, a.LastUsedAt)
	}
	if !a.Revoked || a.TokenHash != "deadbeef" {
		t.Fatalf("revoked/token hash not decoded: %+v", a)
	}
}

func TestPairingDocumentDecode(t *testing.T) {
	str := func(s string) *string { return &s }
	expires := "2026-12-04T10:15:00Z"

	doc := firestoreDocument{
		Fields: map[string]firestoreValue{
			"user_code":  {StringValue: str("ABCD-EFGH")},
			"status":     {StringValue: str(pairingStatusApproved)},
			"name":       {StringValue: str("opencode")},
			"platform":   {StringValue: str("linux")},
			"expires_at": {TimestampValue: &expires},
			"chat_id":    {IntegerValue: str("123")},
			"agent_id":   {StringValue: str("1a2b3c4d5e6f7a8b")},
			"token":      {StringValue: str("agentdm_secret")},
		},
	}

	p := doc.pairing()
	if p.UserCode != "ABCD-EFGH" || p.Status != pairingStatusApproved {
		t.Fatalf("decoded pairing = %+v", p)
	}
	if p.ChatID != 123 || p.AgentID != "1a2b3c4d5e6f7a8b" || p.Token != "agentdm_secret" {
		t.Fatalf("decoded pairing fields = %+v", p)
	}
	if p.ExpiresAt.IsZero() {
		t.Fatal("expires_at not decoded")
	}
}

func TestFirestoreValueHelpers(t *testing.T) {
	raw, err := json.Marshal(stringArrayValue([]string{"send", "clients"}))
	if err != nil {
		t.Fatalf("marshal stringArrayValue: %v", err)
	}
	want := `{"arrayValue":{"values":[{"stringValue":"send"},{"stringValue":"clients"}]}}`
	if string(raw) != want {
		t.Fatalf("stringArrayValue = %s, want %s", raw, want)
	}

	raw, err = json.Marshal(integerArrayValue([]int64{123, -456}))
	if err != nil {
		t.Fatalf("marshal integerArrayValue: %v", err)
	}
	want = `{"arrayValue":{"values":[{"integerValue":"123"},{"integerValue":"-456"}]}}`
	if string(raw) != want {
		t.Fatalf("integerArrayValue = %s, want %s", raw, want)
	}

	raw, err = json.Marshal(booleanValue(true))
	if err != nil {
		t.Fatalf("marshal booleanValue: %v", err)
	}
	if string(raw) != `{"booleanValue":true}` {
		t.Fatalf("booleanValue = %s, want a JSON boolean", raw)
	}
}

func TestSendRequiresAuth(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/send", strings.NewReader(`{"chat_id":1,"text":"hi"}`))
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 (body %s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "invalid or missing token") {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestSendAdminTokenPassesAuth(t *testing.T) {
	previous := adminToken
	adminToken = "test-admin-token"
	t.Cleanup(func() { adminToken = previous })

	req := httptest.NewRequest(http.MethodPost, "/send", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+adminToken)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "text is required") {
		t.Fatalf("body = %s", rec.Body.String())
	}
}

func TestAgentsRequiresAuth(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/agents", nil)
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestAuthTokenRequiresDeviceCode(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/auth/token", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body["status"] != "invalid" {
		t.Fatalf("status field = %v, want invalid", body["status"])
	}
}

func TestAuthDeviceRejectsUnknownFields(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/auth/device",
		strings.NewReader(`{"name":"x","unexpected":true}`))
	req.RemoteAddr = "203.0.113.9:1234"
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
}

func TestAuthDeviceRateLimited(t *testing.T) {
	const ip = "198.51.100.7:1234"
	for i := 0; i < deviceRequestsPerHour; i++ {
		req := httptest.NewRequest(http.MethodPost, "/auth/device", strings.NewReader("not json"))
		req.RemoteAddr = ip
		rec := httptest.NewRecorder()
		newMux().ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("request %d status = %d, want 400 (body %s)", i+1, rec.Code, rec.Body.String())
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/auth/device", strings.NewReader("not json"))
	req.RemoteAddr = ip
	rec := httptest.NewRecorder()
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429 (body %s)", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("rate limited response has no Retry-After header")
	}
}
