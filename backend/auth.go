package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	roleSales    = "salesperson"
	roleApprover = "approver"
	cookieName   = "koya_session"
	sessionLife  = 12 * time.Hour
)

type Actor struct {
	Name string `json:"name"`
	Role string `json:"role"`
	Exp  int64  `json:"exp"`
}

type ctxKey int

const (
	keyActor ctxKey = iota
	keyRequest
)

func actorOf(ctx context.Context) Actor {
	a, _ := ctx.Value(keyActor).(Actor)
	return a
}

func requestID(ctx context.Context) string {
	s, _ := ctx.Value(keyRequest).(string)
	return s
}

func newRequestID() string {
	b := make([]byte, 5)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func sign(secret, payload string) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

func (a *App) setSession(w http.ResponseWriter, who Actor) {
	who.Exp = time.Now().Add(sessionLife).Unix()
	b, _ := json.Marshal(who)
	payload := base64.RawURLEncoding.EncodeToString(b)
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: payload + "." + sign(a.cfg.SessionSecret, payload), Path: "/",
		HttpOnly: true, Secure: strings.HasPrefix(a.cfg.BaseURL, "https://"), SameSite: http.SameSiteLaxMode, MaxAge: int(sessionLife.Seconds())})
}

func (a *App) session(r *http.Request) (Actor, bool) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return Actor{}, false
	}
	payload, sig, ok := strings.Cut(c.Value, ".")
	if !ok || !hmac.Equal([]byte(sig), []byte(sign(a.cfg.SessionSecret, payload))) {
		return Actor{}, false
	}
	b, err := base64.RawURLEncoding.DecodeString(payload)
	var who Actor
	if err != nil || json.Unmarshal(b, &who) != nil || time.Now().Unix() > who.Exp {
		return Actor{}, false
	}
	return who, true
}

func sameCode(a, b string) bool {
	x, y := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}

// throttle caps wrong access codes across the whole app: 20 per minute.
type throttle struct {
	mu    sync.Mutex
	fails []time.Time
}

func (t *throttle) blocked() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	keep := t.fails[:0]
	for _, f := range t.fails {
		if time.Since(f) < time.Minute {
			keep = append(keep, f)
		}
	}
	t.fails = keep
	return len(keep) >= 20
}

func (t *throttle) fail() {
	t.mu.Lock()
	t.fails = append(t.fails, time.Now())
	t.mu.Unlock()
}
