// Device-authorization pairing and token authentication for agents. See
// docs/auth-flow.md for the contract implemented here.
package function

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	agentTokenPrefix = "agentdm_"

	pairingTTL          = 900 * time.Second
	pollIntervalSeconds = 3

	userCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	userCodeLength   = 8

	maxAgentNameRunes = 64
	maxPlatformRunes  = 32

	deviceRequestsPerHour = 10
	pairingFailuresPerMin = 5
	maxRateLimitIPs       = 10000
	maxRateLimitChats     = 5000
	maxAuthHeaderBytes    = 512
	pairingFailureText    = "Invalid or expired pairing code."
	adminScopeAll         = "*"
	pairingStatusPending  = "pending"
	pairingStatusApproved = "approved"
	pairingStatusDenied   = "denied"

	scopeSend    = "send"
	scopeClients = "clients"
)

// defaultScopes are granted to every paired agent. Broadcasts are never part of
// an agent's scopes; they always require the admin token.
var defaultScopes = []string{scopeSend, scopeClients}

var (
	deviceLimiter = newRateLimiter(deviceRequestsPerHour, time.Hour, maxRateLimitIPs)
	pairFailures  = newRateLimiter(pairingFailuresPerMin, time.Minute, maxRateLimitChats)

	telegramUsername = &usernameCache{ttl: time.Hour, failureTTL: time.Minute}
)

// Agent is a paired client authenticated by its own token. The plaintext token
// is only ever returned once, by POST /auth/token.
type Agent struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Platform   string     `json:"platform"`
	Scopes     []string   `json:"scopes"`
	ChatIDs    []int64    `json:"chat_ids"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	Revoked    bool       `json:"revoked"`
	TokenHash  string     `json:"-"`
}

// hasChat reports whether the agent is paired with the given chat.
func (a *Agent) hasChat(chatID int64) bool {
	if a == nil {
		return false
	}
	for _, id := range a.ChatIDs {
		if id == chatID {
			return true
		}
	}
	return false
}

// hasScope reports whether the agent was granted a capability. Agents created by
// pairing always get defaultScopes; the column exists so an agent can be
// narrowed later without changing the token.
func (a *Agent) hasScope(scope string) bool {
	if a == nil {
		return false
	}
	for _, s := range a.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// principal is the authenticated caller of an endpoint: either the admin or a
// paired agent.
type principal struct {
	Admin bool
	Agent *Agent
}

// authError carries the HTTP status that authenticate wants the handler to use.
type authError struct {
	status  int
	message string
}

func (e *authError) Error() string { return e.message }

// authenticationFailed is returned by authenticate when the request carries no
// usable credential.
func authenticationFailed(status int, message string) error {
	return &authError{status: status, message: message}
}

// rateEntry tracks one key's usage inside the current window.
type rateEntry struct {
	count int
	reset time.Time
}

// rateLimiter is a small bounded in-memory limiter. Expired entries are swept
// periodically and the map never exceeds maxEntries, so a hostile client cannot
// grow memory without bound.
type rateLimiter struct {
	mu         sync.Mutex
	limit      int
	window     time.Duration
	maxEntries int
	entries    map[string]*rateEntry
	lastSweep  time.Time
	now        func() time.Time
}

func newRateLimiter(limit int, window time.Duration, maxEntries int) *rateLimiter {
	return &rateLimiter{
		limit:      limit,
		window:     window,
		maxEntries: maxEntries,
		entries:    make(map[string]*rateEntry),
		now:        time.Now,
	}
}

// allow records a hit for key and reports whether it is within the limit.
func (l *rateLimiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	l.sweepLocked(now)

	entry, ok := l.entries[key]
	if !ok {
		l.makeRoomLocked()
		entry = &rateEntry{reset: now.Add(l.window)}
		l.entries[key] = entry
	}
	if entry.count >= l.limit {
		return false
	}
	entry.count++
	return true
}

// exceeded reports whether key has already used up its limit.
func (l *rateLimiter) exceeded(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	l.sweepLocked(now)
	entry, ok := l.entries[key]
	return ok && entry.count >= l.limit && now.Before(entry.reset)
}

// fail records a failed attempt for key.
func (l *rateLimiter) fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	l.sweepLocked(now)
	entry, ok := l.entries[key]
	if !ok {
		l.makeRoomLocked()
		entry = &rateEntry{reset: now.Add(l.window)}
		l.entries[key] = entry
	}
	entry.count++
}

// reset clears the usage recorded for key.
func (l *rateLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

func (l *rateLimiter) sweepLocked(now time.Time) {
	if !l.lastSweep.IsZero() && now.Sub(l.lastSweep) < l.window {
		return
	}
	l.lastSweep = now
	for key, entry := range l.entries {
		if !now.Before(entry.reset) {
			delete(l.entries, key)
		}
	}
}

func (l *rateLimiter) makeRoomLocked() {
	if len(l.entries) < l.maxEntries {
		return
	}
	// Drop the entry that expires soonest; it is the oldest under a fixed
	// window and therefore the cheapest to forget.
	var oldestKey string
	var oldest time.Time
	for key, entry := range l.entries {
		if oldestKey == "" || entry.reset.Before(oldest) {
			oldestKey = key
			oldest = entry.reset
		}
	}
	if oldestKey != "" {
		delete(l.entries, oldestKey)
	}
}

// randomBytes returns n cryptographically random bytes.
func randomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

// newAgentToken returns a fresh agent token: agentdm_ + base64url(32 bytes).
func newAgentToken() (string, error) {
	b, err := randomBytes(32)
	if err != nil {
		return "", err
	}
	return agentTokenPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// newDeviceCode returns a fresh poll credential: base64url(32 bytes).
func newDeviceCode() (string, error) {
	b, err := randomBytes(32)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// newAgentID returns 16 lowercase hex characters.
func newAgentID() (string, error) {
	b, err := randomBytes(8)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// newUserCode returns an 8 character code from the unambiguous alphabet.
func newUserCode() (string, error) {
	max := big.NewInt(int64(len(userCodeAlphabet)))
	code := make([]byte, userCodeLength)
	for i := range code {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		code[i] = userCodeAlphabet[n.Int64()]
	}
	return string(code), nil
}

// hashToken returns the stored form of a token: lowercase SHA-256 hex.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// normalizeUserCode removes separators and upper-cases, so "abcd-efgh",
// "ABCD EFGH" and "abcd_efgh" all become "ABCDEFGH".
func normalizeUserCode(code string) string {
	var b strings.Builder
	b.Grow(len(code))
	for _, r := range strings.ToUpper(code) {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		}
	}
	return b.String()
}

// formatUserCode renders a normalized code as XXXX-XXXX.
func formatUserCode(code string) string {
	code = normalizeUserCode(code)
	if len(code) <= 4 {
		return code
	}
	return code[:4] + "-" + code[4:]
}

// usernameCache caches the bot username used to build t.me pairing links.
type usernameCache struct {
	mu         sync.Mutex
	username   string
	expires    time.Time
	ttl        time.Duration
	failureTTL time.Duration
}

func (c *usernameCache) get(ctx context.Context) string {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := time.Now()
	if now.Before(c.expires) {
		return c.username
	}
	username, err := fetchBotUsername(ctx)
	if err != nil {
		log.Printf("telegram getMe: %v", err)
		c.username = ""
		c.expires = now.Add(c.failureTTL)
		return ""
	}
	c.username = username
	c.expires = now.Add(c.ttl)
	return username
}

// fetchBotUsername asks Telegram which bot the token belongs to. The token is
// part of the request URL inside callTelegram and is never logged.
func fetchBotUsername(ctx context.Context) (string, error) {
	raw, err := callTelegram(ctx, "getMe", map[string]any{})
	if err != nil {
		return "", err
	}
	var me struct {
		Username string `json:"username"`
	}
	if err := json.Unmarshal(raw, &me); err != nil {
		return "", fmt.Errorf("decode getMe response: %w", err)
	}
	return strings.TrimPrefix(strings.TrimSpace(me.Username), "@"), nil
}

// botUsername prefers TELEGRAM_BOT_USERNAME and falls back to a cached getMe.
func botUsername(ctx context.Context) string {
	if name := strings.TrimSpace(os.Getenv("TELEGRAM_BOT_USERNAME")); name != "" {
		return strings.TrimPrefix(name, "@")
	}
	return telegramUsername.get(ctx)
}

// verificationURI builds the Telegram deep link that starts a pairing.
func verificationURI(ctx context.Context, userCode string) string {
	username := botUsername(ctx)
	if username == "" {
		return ""
	}
	return "https://t.me/" + username + "?start=pair_" + normalizeUserCode(userCode)
}

// requestBaseURL returns PUBLIC_BASE_URL or the URL the request arrived on.
func requestBaseURL(r *http.Request) string {
	if publicBaseURL != "" {
		return publicBaseURL
	}
	// Cloud Run sets X-Forwarded-Proto; plain local HTTP has no TLS and no
	// proxy header, so derive the scheme from the request instead of assuming
	// https (which would break local pairing tests and emulators).
	proto := r.Header.Get("X-Forwarded-Proto")
	if proto == "" {
		proto = "http"
		if r.TLS != nil {
			proto = "https"
		}
	}
	return proto + "://" + r.Host
}

// clientIP extracts the caller's IP. Cloud Run appends the real client address
// to X-Forwarded-For, so the right-most entry is the one that cannot be spoofed.
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			if ip := strings.TrimSpace(parts[i]); ip != "" {
				return ip
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// authenticate resolves the bearer token to the admin principal or a paired
// agent. The admin check runs first and in constant time.
func authenticate(r *http.Request) (principal, error) {
	header := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return principal{}, authenticationFailed(http.StatusUnauthorized, "invalid or missing token")
	}
	token := strings.TrimSpace(header[len(prefix):])
	if token == "" || len(token) > maxAuthHeaderBytes {
		return principal{}, authenticationFailed(http.StatusUnauthorized, "invalid or missing token")
	}

	if adminToken != "" && subtle.ConstantTimeCompare([]byte(token), []byte(adminToken)) == 1 {
		return principal{Admin: true}, nil
	}
	if !strings.HasPrefix(token, agentTokenPrefix) {
		return principal{}, authenticationFailed(http.StatusUnauthorized, "invalid or missing token")
	}

	agent, err := store.agentByTokenHash(r.Context(), hashToken(token))
	if err != nil {
		log.Printf("look up agent token: %v", err)
		return principal{}, authenticationFailed(http.StatusBadGateway, "agent lookup failed")
	}
	if agent == nil {
		return principal{}, authenticationFailed(http.StatusUnauthorized, "invalid or missing token")
	}
	return principal{Agent: agent}, nil
}

// writeAuthError renders an authenticate error as JSON.
func writeAuthError(w http.ResponseWriter, err error) {
	status := http.StatusUnauthorized
	message := "invalid or missing token"
	var ae *authError
	if errors.As(err, &ae) {
		status = ae.status
		message = ae.message
	}
	if status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", `Bearer realm="agentdm"`)
	}
	writeJSON(w, status, errBody(message))
}

// authorizeSend decides whether p may send to target. It returns ok=true when
// the send is allowed, otherwise the HTTP status and message to report.
func authorizeSend(p principal, target chatTarget) (status int, message string, ok bool) {
	if target.All {
		if !p.Admin {
			return http.StatusForbidden, "broadcast requires the admin token", false
		}
		return 0, "", true
	}
	if target.ID == 0 {
		return http.StatusBadRequest, `chat_id is required (number or "all")`, false
	}
	if p.Admin {
		return 0, "", true
	}
	if p.Agent == nil {
		return http.StatusUnauthorized, "invalid or missing token", false
	}
	if !p.Agent.hasScope(scopeSend) {
		return http.StatusForbidden, "token is not allowed to send messages", false
	}
	if !p.Agent.hasChat(target.ID) {
		return http.StatusForbidden, "agent is not paired with this chat", false
	}
	return 0, "", true
}

// filterClients keeps only the chats an agent is paired with.
func filterClients(clients []Client, chatIDs []int64) []Client {
	allowed := make(map[int64]struct{}, len(chatIDs))
	for _, id := range chatIDs {
		allowed[id] = struct{}{}
	}
	filtered := make([]Client, 0, len(clients))
	for _, client := range clients {
		if _, ok := allowed[client.ChatID]; ok {
			filtered = append(filtered, client)
		}
	}
	return filtered
}

// decodeOptionalJSON is decodeJSON for endpoints whose body may be absent.
func decodeOptionalJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

func invalidDeviceBody(message string) map[string]any {
	return map[string]any{"ok": false, "status": "invalid", "error": message}
}

// handleAuthDevice starts a pairing. It is public and rate limited per IP.
func handleAuthDevice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if !deviceLimiter.allow(clientIP(r)) {
		w.Header().Set("Retry-After", "3600")
		writeJSON(w, http.StatusTooManyRequests,
			errBody("too many device authorization requests; try again later"))
		return
	}

	var req struct {
		Name     string `json:"name"`
		Platform string `json:"platform"`
	}
	if err := decodeOptionalJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, errBody(err.Error()))
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "agent"
	}
	if utf8.RuneCountInString(name) > maxAgentNameRunes {
		writeJSON(w, http.StatusBadRequest, errBody(
			fmt.Sprintf("name is longer than %d characters", maxAgentNameRunes)))
		return
	}
	platform := strings.TrimSpace(req.Platform)
	if utf8.RuneCountInString(platform) > maxPlatformRunes {
		writeJSON(w, http.StatusBadRequest, errBody(
			fmt.Sprintf("platform is longer than %d characters", maxPlatformRunes)))
		return
	}

	deviceCode, err := newDeviceCode()
	if err != nil {
		log.Printf("generate device code: %v", err)
		writeJSON(w, http.StatusInternalServerError, errBody("could not start pairing"))
		return
	}
	userCode, err := newUserCode()
	if err != nil {
		log.Printf("generate user code: %v", err)
		writeJSON(w, http.StatusInternalServerError, errBody("could not start pairing"))
		return
	}

	now := time.Now().UTC()
	p := &pairing{
		DeviceHash: hashToken(deviceCode),
		UserCode:   formatUserCode(userCode),
		Status:     pairingStatusPending,
		Name:       name,
		Platform:   platform,
		CreatedAt:  now,
		ExpiresAt:  now.Add(pairingTTL),
	}
	if err := store.createPairing(r.Context(), p); err != nil {
		log.Printf("create pairing: %v", err)
		writeJSON(w, http.StatusBadGateway, errBody("could not start pairing"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"device_code":      deviceCode,
		"user_code":        p.UserCode,
		"verification_uri": verificationURI(r.Context(), userCode),
		"expires_in":       int(pairingTTL / time.Second),
		"interval":         pollIntervalSeconds,
	})
}

// handleAuthToken exchanges a poll credential for the agent token. Known flows
// always answer 200 with a status field so clients can keep polling.
func handleAuthToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}

	var req struct {
		DeviceCode string `json:"device_code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, errBody(err.Error()))
		return
	}
	if strings.TrimSpace(req.DeviceCode) == "" {
		writeJSON(w, http.StatusBadRequest, invalidDeviceBody("device_code is required"))
		return
	}
	deviceCode := strings.TrimSpace(req.DeviceCode)

	p, err := store.pairingByDeviceHash(r.Context(), hashToken(deviceCode))
	if err != nil {
		log.Printf("look up pairing: %v", err)
		writeJSON(w, http.StatusBadGateway, errBody("could not check pairing"))
		return
	}
	if p == nil {
		writeJSON(w, http.StatusBadRequest, invalidDeviceBody("unknown device_code"))
		return
	}

	if !p.ExpiresAt.IsZero() && time.Now().UTC().After(p.ExpiresAt) {
		if err := store.deletePairing(r.Context(), p.DeviceHash); err != nil {
			log.Printf("delete expired pairing: %v", err)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": "expired"})
		return
	}

	switch p.Status {
	case pairingStatusPending:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": "pending"})

	case pairingStatusApproved:
		if p.Token == "" || p.AgentID == "" {
			writeJSON(w, http.StatusBadRequest, invalidDeviceBody("unknown device_code"))
			return
		}
		agent, err := store.agentByID(r.Context(), p.AgentID)
		if err != nil {
			log.Printf("load approved agent %s: %v", p.AgentID, err)
			writeJSON(w, http.StatusBadGateway, errBody("could not load agent"))
			return
		}
		if agent == nil {
			agent = &Agent{
				ID:        p.AgentID,
				Name:      p.Name,
				Platform:  p.Platform,
				Scopes:    append([]string(nil), defaultScopes...),
				ChatIDs:   []int64{p.ChatID},
				CreatedAt: p.CreatedAt,
			}
		}
		// The token is delivered exactly once; the pairing is consumed first so
		// a second poll cannot replay it.
		if err := store.deletePairing(r.Context(), p.DeviceHash); err != nil {
			log.Printf("consume pairing: %v", err)
			writeJSON(w, http.StatusBadGateway, errBody("could not complete pairing"))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"status":   "approved",
			"token":    p.Token,
			"agent":    agent,
			"base_url": requestBaseURL(r),
		})

	case pairingStatusDenied:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": "denied"})

	default:
		writeJSON(w, http.StatusBadRequest, invalidDeviceBody("unknown device_code"))
	}
}

// handleAuthMe describes the caller's credential.
func handleAuthMe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	p, err := authenticate(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	if p.Admin {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"auth":   "admin",
			"scopes": []string{adminScopeAll},
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"auth":  "agent",
		"agent": p.Agent,
	})
}

// handleAuthRevoke revokes the caller's agent (agent token) or a named agent
// (admin token).
func handleAuthRevoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	p, err := authenticate(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}

	if !p.Admin {
		if p.Agent == nil {
			writeAuthError(w, authenticationFailed(http.StatusUnauthorized, "invalid or missing token"))
			return
		}
		revoked, err := store.revokeAgent(r.Context(), p.Agent.ID)
		if err != nil {
			log.Printf("revoke agent %s: %v", p.Agent.ID, err)
			writeJSON(w, http.StatusBadGateway, errBody("could not revoke agent"))
			return
		}
		log.Printf("agent %s revoked itself", p.Agent.ID)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revoked": revoked})
		return
	}

	var req struct {
		AgentID string `json:"agent_id"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, errBody(err.Error()))
		return
	}
	agentID := strings.TrimSpace(req.AgentID)
	if agentID == "" {
		writeJSON(w, http.StatusBadRequest, errBody("agent_id is required"))
		return
	}

	var revoked int
	if agentID == "all" {
		revoked, err = store.revokeAllAgents(r.Context())
	} else {
		revoked, err = store.revokeAgent(r.Context(), agentID)
	}
	if err != nil {
		log.Printf("revoke agent(s) %q: %v", agentID, err)
		writeJSON(w, http.StatusBadGateway, errBody("could not revoke agent"))
		return
	}
	log.Printf("admin revoked %d agent(s) via %q", revoked, agentID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "revoked": revoked})
}

// handleAgents lists every agent. Admin only.
func handleAgents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	p, err := authenticate(r)
	if err != nil {
		writeAuthError(w, err)
		return
	}
	if !p.Admin {
		writeJSON(w, http.StatusForbidden, errBody("admin token required"))
		return
	}

	agents, err := store.listAgents(r.Context())
	if err != nil {
		log.Printf("list agents: %v", err)
		writeJSON(w, http.StatusBadGateway, errBody("could not list agents"))
		return
	}
	if agents == nil {
		agents = []Agent{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"count":  len(agents),
		"agents": agents,
	})
}
