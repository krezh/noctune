package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

// sessionTTL is how long a session cookie stays valid, for both Discord
// OAuth logins and WEB_AUTH_TOKEN logins.
const sessionTTL = 7 * 24 * time.Hour

// session is one logged-in browser's identity and permissions.
//
// A Discord OAuth login populates DiscordUserID, Username, AvatarURL and
// AllowedGuildID (the intersection, computed once at login, of the
// user's guilds and the guilds the bot is in) and leaves Trusted false.
// A WEB_AUTH_TOKEN login sets Trusted true and leaves the rest zero —
// it carries no Discord identity, so it cannot be voice-gated and is
// granted access to every guild, exactly like the old shared-token
// cookie did. TokenHash ties it to the token it was created with, so changing
// or removing WEB_AUTH_TOKEN ends the session.
type session struct {
	ID             string              `json:"i"`
	DiscordUserID  string              `json:"u,omitempty"`
	Username       string              `json:"n,omitempty"`
	AvatarURL      string              `json:"a,omitempty"`
	AllowedGuildID map[string]struct{} `json:"g,omitempty"`
	Trusted        bool                `json:"t,omitempty"`
	TokenHash      string              `json:"h,omitempty"`
	ExpiresAt      time.Time           `json:"e"`
}

func (s *session) canAccessGuild(guildID string) bool {
	if s.Trusted {
		return true
	}
	_, ok := s.AllowedGuildID[guildID]
	return ok
}

type sessionSignal struct {
	done      chan struct{}
	expiresAt time.Time
	refs      int
}

// sessionStore signs cookie payloads and tracks process-local revocations.
// Signed sessions survive restarts; revocations intentionally do not.
type sessionStore struct {
	key     []byte
	mu      sync.Mutex
	revoked map[string]time.Time
	signals map[string]*sessionSignal
}

// newSessionStore builds the signer from cfg.SessionSecret. Left unset, it
// generates a random key for this process's lifetime.
func newSessionStore(secret string) *sessionStore {
	key := []byte(secret)
	if secret == "" {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			panic("noctune: generate session signing key: " + err.Error())
		}
		log.Print("noctune: SESSION_SECRET is not set — generated a random key for this run")
	}
	return &sessionStore{
		key:     key,
		revoked: make(map[string]time.Time),
		signals: make(map[string]*sessionSignal),
	}
}

func (s *sessionStore) sign(payload []byte) string {
	mac := hmac.New(sha256.New, s.key)
	mac.Write(payload)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// tokenHash is keyed because the session payload is readable by its holder.
func (s *sessionStore) tokenHash(token string) string {
	return s.sign([]byte("web-auth-token:" + token))
}

func (s *sessionStore) matchesToken(sess *session, token string) bool {
	return token != "" && hmac.Equal([]byte(sess.TokenHash), []byte(s.tokenHash(token)))
}

func (s *sessionStore) create(sess *session) (string, error) {
	id := make([]byte, 32)
	if _, err := rand.Read(id); err != nil {
		return "", err
	}
	sess.ID = base64.RawURLEncoding.EncodeToString(id)
	sess.ExpiresAt = time.Now().Add(sessionTTL)
	payload, err := json.Marshal(sess)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	return encoded + "." + s.sign(payload), nil
}

// get verifies and decodes a cookie value produced by create.
func (s *sessionStore) get(cookieValue string) (*session, bool) {
	sess, ok := s.decode(cookieValue)
	now := time.Now()
	if !ok || sess.ID == "" || now.After(sess.ExpiresAt) {
		return nil, false
	}
	s.mu.Lock()
	s.cleanupRevocationsLocked(now)
	_, revoked := s.revoked[sess.ID]
	s.mu.Unlock()
	if revoked {
		return nil, false
	}
	return sess, true
}

func (s *sessionStore) decode(cookieValue string) (*session, bool) {
	encoded, sig, ok := strings.Cut(cookieValue, ".")
	if !ok {
		return nil, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, false
	}
	if !hmac.Equal([]byte(sig), []byte(s.sign(payload))) {
		return nil, false
	}
	var sess session
	if err := json.Unmarshal(payload, &sess); err != nil {
		return nil, false
	}
	return &sess, true
}

func (s *sessionStore) revoke(cookieValue string) {
	sess, ok := s.decode(cookieValue)
	if !ok {
		return
	}
	s.mu.Lock()
	s.cleanupRevocationsLocked(time.Now())
	s.revoked[sess.ID] = sess.ExpiresAt
	if signal, exists := s.signals[sess.ID]; exists {
		delete(s.signals, sess.ID)
		close(signal.done)
	}
	s.mu.Unlock()
}

func (s *sessionStore) revocationSignal(sessionID string, expiresAt time.Time) (<-chan struct{}, func(), bool) {
	s.mu.Lock()
	s.cleanupRevocationsLocked(time.Now())
	if _, revoked := s.revoked[sessionID]; revoked {
		s.mu.Unlock()
		return nil, nil, false
	}
	signal, exists := s.signals[sessionID]
	if !exists {
		signal = &sessionSignal{done: make(chan struct{}), expiresAt: expiresAt}
		s.signals[sessionID] = signal
	}
	signal.refs++
	s.mu.Unlock()

	var once sync.Once
	release := func() {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			current, exists := s.signals[sessionID]
			if !exists || current != signal {
				return
			}
			signal.refs--
			if signal.refs == 0 {
				delete(s.signals, sessionID)
			}
		})
	}
	return signal.done, release, true
}

func (s *sessionStore) cleanupRevocationsLocked(now time.Time) {
	for id, expiresAt := range s.revoked {
		if now.After(expiresAt) {
			delete(s.revoked, id)
		}
	}
	for id, signal := range s.signals {
		if now.After(signal.expiresAt) {
			delete(s.signals, id)
			close(signal.done)
		}
	}
}

type contextKey int

const sessionContextKey contextKey = iota

func contextWithSession(ctx context.Context, sess *session) context.Context {
	return context.WithValue(ctx, sessionContextKey, sess)
}

func sessionFromContext(ctx context.Context) *session {
	sess, _ := ctx.Value(sessionContextKey).(*session)
	return sess
}

// isSecureRequest reports whether the request arrived over TLS, either
// directly or (per a reverse proxy's forwarded-proto header) upstream of
// one — it decides the Secure attribute on cookies we set, so plain http
// local/dev use keeps working without a separate config flag.
func isSecureRequest(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"
}
