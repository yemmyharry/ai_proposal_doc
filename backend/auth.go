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
	"net"
	"net/http"
	"strings"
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

// sessionKey includes the access code, so changing a code signs out everyone who used it.
func (a *App) sessionKey(role string) string {
	code := a.cfg.SalesCode
	if role == roleApprover {
		code = a.cfg.ApproveCode
	}
	return a.cfg.SessionSecret + "\x00" + code
}

func (a *App) setSession(w http.ResponseWriter, who Actor) {
	who.Exp = time.Now().Add(sessionLife).Unix()
	b, _ := json.Marshal(who)
	payload := base64.RawURLEncoding.EncodeToString(b)
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: payload + "." + sign(a.sessionKey(who.Role), payload), Path: "/",
		HttpOnly: true, Secure: strings.HasPrefix(a.cfg.BaseURL, "https://"), SameSite: http.SameSiteLaxMode, MaxAge: int(sessionLife.Seconds())})
}

func (a *App) session(r *http.Request) (Actor, bool) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return Actor{}, false
	}
	payload, sig, ok := strings.Cut(c.Value, ".")
	if !ok {
		return Actor{}, false
	}
	b, err := base64.RawURLEncoding.DecodeString(payload)
	var who Actor
	// The role only picks the key. Nothing in the payload is trusted until the signature matches.
	if err != nil || json.Unmarshal(b, &who) != nil || (who.Role != roleSales && who.Role != roleApprover) ||
		!hmac.Equal([]byte(sig), []byte(sign(a.sessionKey(who.Role), payload))) || time.Now().Unix() > who.Exp {
		return Actor{}, false
	}
	return who, true
}

func sameCode(a, b string) bool {
	x, y := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}

// Wrong codes are counted per visitor, so one attacker cannot lock everyone out.
const (
	loginWindow   = "15 minutes"
	loginAttempts = 10
)

func (s *Store) LoginBlocked(ctx context.Context, ip string) (blocked bool, err error) {
	err = s.db.QueryRow(ctx, `SELECT count(*) >= $2 FROM login_failures WHERE ip=$1 AND created_at > now() - interval '`+loginWindow+`'`, ip, loginAttempts).Scan(&blocked)
	return
}

func (s *Store) LoginFailed(ctx context.Context, ip string) error {
	if _, err := s.db.Exec(ctx, `DELETE FROM login_failures WHERE created_at < now() - interval '1 day'`); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `INSERT INTO login_failures (ip) VALUES ($1)`, ip)
	return err
}

func (a *App) clientIP(r *http.Request) string {
	ip := ""
	if a.cfg.ClientIPHeader != "" {
		ip = strings.TrimSpace(r.Header.Get(a.cfg.ClientIPHeader))
	}
	if ip == "" {
		ip, _, _ = net.SplitHostPort(r.RemoteAddr)
	}
	return ip[:min(len(ip), 64)]
}
