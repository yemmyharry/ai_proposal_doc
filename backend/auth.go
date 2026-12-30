package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

const (
	roleSales    = "salesperson"
	roleApprover = "approver"
	cookieName   = "koya_session"
	sessionLife  = 12 * time.Hour
)

// Actor is the signed-in person. It is read from the database on every request,
// so switching an account off takes effect at once.
type Actor struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name"`
	Role  string `json:"role"`
	hash  string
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

// seal makes a signed token for a user. The key includes the password hash, so
// a new password ends every session and uses up every reset link.
func (a *App) seal(purpose string, u Actor, life time.Duration) string {
	payload := u.ID + "." + strconv.FormatInt(time.Now().Add(life).Unix(), 10)
	return payload + "." + sign(a.cfg.SessionSecret+"\x00"+purpose+"\x00"+u.hash, payload)
}

func (a *App) unseal(ctx context.Context, purpose, token string) (Actor, bool, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return Actor{}, false, nil
	}
	exp, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return Actor{}, false, nil
	}
	u, err := a.store.User(ctx, "id::text", parts[0])
	if errors.Is(err, pgx.ErrNoRows) {
		return Actor{}, false, nil
	}
	if err != nil {
		return Actor{}, false, err
	}
	ok := hmac.Equal([]byte(parts[2]), []byte(sign(a.cfg.SessionSecret+"\x00"+purpose+"\x00"+u.hash, parts[0]+"."+parts[1])))
	return u, ok, nil
}

func (a *App) setSession(w http.ResponseWriter, u Actor) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: a.seal("session", u, sessionLife), Path: "/",
		HttpOnly: true, Secure: strings.HasPrefix(a.cfg.BaseURL, "https://"), SameSite: http.SameSiteLaxMode, MaxAge: int(sessionLife.Seconds())})
}

func (a *App) session(r *http.Request) (Actor, bool, error) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return Actor{}, false, nil
	}
	return a.unseal(r.Context(), "session", c.Value)
}

// User finds an active account. The column is always a constant from this file.
func (s *Store) User(ctx context.Context, column, value string) (u Actor, err error) {
	err = s.db.QueryRow(ctx, `SELECT id::text, email, name, role, password_hash FROM users WHERE active AND `+column+`=$1`, value).
		Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.hash)
	return
}

func sameCode(a, b string) bool {
	x, y := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}

// Attempts are counted per key (a visitor or an address), so one attacker cannot
// lock everyone out.
func (s *Store) tooMany(ctx context.Context, key string, limit int) (blocked bool, err error) {
	err = s.db.QueryRow(ctx, `SELECT count(*) >= $2 FROM login_failures WHERE ip=$1 AND created_at > now() - interval '15 minutes'`, key, limit).Scan(&blocked)
	return
}

func (s *Store) countAttempt(ctx context.Context, key string) error {
	if _, err := s.db.Exec(ctx, `DELETE FROM login_failures WHERE created_at < now() - interval '1 day'`); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `INSERT INTO login_failures (ip) VALUES ($1)`, key)
	return err
}

const loginAttempts = 10

func (a *App) limit(ctx context.Context, key string, n int) error {
	blocked, err := a.store.tooMany(ctx, key, n)
	if err == nil && blocked {
		err = &apiError{429, "Too many attempts. Wait 15 minutes and try again."}
	}
	return err
}

func hashPassword(p string) (string, error) {
	if utf8.RuneCountInString(p) < 8 {
		return "", badRequest("Use a password of at least 8 characters.")
	}
	if len(p) > 72 { // bcrypt reads no further
		return "", badRequest("Use a password of at most 72 characters.")
	}
	b, err := bcrypt.GenerateFromPassword([]byte(p), bcrypt.DefaultCost)
	return string(b), err
}

func (a *App) signupInfo(w http.ResponseWriter, r *http.Request) error {
	writeJSON(w, 200, map[string]bool{"open": a.cfg.OpenSignup, "can_reset": a.mailer.ready()})
	return nil
}

func (a *App) signup(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Name, Email, Password, Role, Code string }
	if err := decode(r, &in); err != nil {
		return err
	}
	in.Name, in.Email = strings.Join(strings.Fields(in.Name), " "), strings.ToLower(strings.TrimSpace(in.Email))
	if in.Name == "" || len(in.Name) > 80 {
		return badRequest("Enter your name.")
	}
	if !validEmail(in.Email) || len(in.Email) > 254 {
		return badRequest("Enter a valid email address.")
	}
	code, ok := map[string]string{roleSales: a.cfg.SalesCode, roleApprover: a.cfg.ApproveCode}[in.Role]
	if !ok {
		return badRequest("Choose a role.")
	}
	ip := a.clientIP(r)
	if err := a.limit(r.Context(), "signup:"+ip, 20); err != nil {
		return err
	}
	if err := a.store.countAttempt(r.Context(), "signup:"+ip); err != nil {
		return err
	}
	if !a.cfg.OpenSignup && !sameCode(strings.TrimSpace(in.Code), code) {
		return forbidden("That invite code is not right for this role.")
	}
	hash, err := hashPassword(in.Password)
	if err != nil {
		return err
	}
	u := Actor{Email: in.Email, Name: in.Name, Role: in.Role, hash: hash}
	err = a.store.db.QueryRow(r.Context(), `INSERT INTO users (email, name, role, password_hash) VALUES ($1,$2,$3,$4)
		ON CONFLICT (email) DO NOTHING RETURNING id::text`, u.Email, u.Name, u.Role, u.hash).Scan(&u.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return conflict("There is already an account with this email. Sign in instead, or use another email for the other role.")
	}
	if err != nil {
		return err
	}
	slog.Info("account created", "user", u.ID, "role", u.Role, "request_id", requestID(r.Context()))
	a.setSession(w, u)
	w.WriteHeader(204)
	return nil
}

// noUser keeps the answer for an unknown email as slow as for a wrong password.
var noUser, _ = bcrypt.GenerateFromPassword([]byte("no such user"), bcrypt.DefaultCost)

func (a *App) login(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Email, Password string }
	if err := decode(r, &in); err != nil {
		return err
	}
	ip := a.clientIP(r)
	if err := a.limit(r.Context(), ip, loginAttempts); err != nil {
		return err
	}
	u, err := a.store.User(r.Context(), "email", strings.ToLower(strings.TrimSpace(in.Email)))
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	hash := []byte(u.hash)
	if err != nil {
		hash = noUser
	}
	if bcrypt.CompareHashAndPassword(hash, []byte(in.Password)) != nil || err != nil {
		if err := a.store.countAttempt(r.Context(), ip); err != nil {
			return err
		}
		return &apiError{401, "The email or password is not right."}
	}
	a.setSession(w, u)
	w.WriteHeader(204)
	return nil
}

// forgot always gives the same answer, so it cannot be used to find accounts.
func (a *App) forgot(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Email string }
	if err := decode(r, &in); err != nil {
		return err
	}
	if !a.mailer.ready() {
		return conflict("Email is not set up, so a reset link cannot be sent.")
	}
	if err := a.publicAddress(r); err != nil {
		return err
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if !validEmail(email) || len(email) > 254 {
		return badRequest("Enter a valid email address.")
	}
	for key, n := range map[string]int{"forgot:" + a.clientIP(r): 10, "forgot:" + email: 3} {
		if err := a.limit(r.Context(), key, n); err != nil {
			return err
		}
		if err := a.store.countAttempt(r.Context(), key); err != nil {
			return err
		}
	}
	u, err := a.store.User(r.Context(), "email", email)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil {
		// After "#", so the token never reaches a server log.
		link := a.cfg.BaseURL + "/reset#" + a.seal("reset", u, time.Hour)
		ctx := context.WithoutCancel(r.Context())
		go func() {
			if _, err := a.mailer.Send(ctx, Email{To: u.Email, ToName: u.Name, Subject: "Reset your Koya Proposals password",
				Text: "Hi " + u.Name + ",\n\nUse this link to choose a new password. It works once, for one hour.\n\n" + link + "\n\nIf you did not ask for this, ignore this email."}, link); err != nil {
				slog.Error("reset email failed", "user", u.ID, "error", err, "request_id", requestID(ctx))
			}
		}()
	}
	w.WriteHeader(204)
	return nil
}

func (a *App) reset(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Token, Password string }
	if err := decode(r, &in); err != nil {
		return err
	}
	u, ok, err := a.unseal(r.Context(), "reset", in.Token)
	if err != nil {
		return err
	}
	if !ok {
		return badRequest("This link has expired or was already used. Ask for a new one.")
	}
	old := u.hash
	if u.hash, err = hashPassword(in.Password); err != nil {
		return err
	}
	tag, err := a.store.db.Exec(r.Context(), `UPDATE users SET password_hash=$2 WHERE id=$1 AND password_hash=$3`, u.ID, u.hash, old)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return badRequest("This link has expired or was already used. Ask for a new one.")
	}
	a.setSession(w, u)
	w.WriteHeader(204)
	return nil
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
