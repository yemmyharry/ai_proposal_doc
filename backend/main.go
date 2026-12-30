package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type Config struct {
	Port, DatabaseURL, BaseURL, StaticDir string
	SessionSecret, SalesCode, ApproveCode string
	AnthropicKey, Model                   string
	BrevoKey, BrevoURL, EmailFrom         string
	DailyClaudeLimit                      int
	DailyClaudeBudget                     float64 // US dollars
	ClientIPHeader                        string
	OpenSignup                            bool // anyone may create an account, without an invite code
	DailyEmailLimit                       int
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// publicURL is the address clients use. Links in emails are built from it.
func publicURL(port string) string {
	u := env("APP_BASE_URL", env("RENDER_EXTERNAL_URL", env("RAILWAY_PUBLIC_DOMAIN", "http://localhost:"+port)))
	if !strings.Contains(u, "://") {
		u = "https://" + u
	}
	return strings.TrimRight(u, "/")
}

func isLocal(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return host == "localhost" || strings.HasPrefix(host, "127.") || host == "::1"
}

func loadConfig() (Config, error) {
	c := Config{
		Port: env("PORT", "8080"), DatabaseURL: env("DATABASE_URL", ""), StaticDir: env("STATIC_DIR", "../frontend/dist"),
		SessionSecret: env("SESSION_SECRET", ""), SalesCode: env("SALES_ACCESS_CODE", ""), ApproveCode: env("APPROVER_ACCESS_CODE", ""),
		AnthropicKey: env("ANTHROPIC_API_KEY", ""), Model: env("CLAUDE_MODEL", "claude-opus-5-6"),
		BrevoKey: env("BREVO_API_KEY", ""), BrevoURL: env("BREVO_API_URL", "https://api.brevo.com/v3/smtp/email"), EmailFrom: env("EMAIL_FROM", ""),
	}
	c.BaseURL = publicURL(c.Port)
	if u, err := url.Parse(c.BaseURL); err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return c, errors.New("APP_BASE_URL must be a full address, such as https://proposals.example.com")
	}
	// The proxy header that carries the visitor's real address, where visitors cannot forge it.
	switch {
	case os.Getenv("RAILWAY_ENVIRONMENT_NAME") != "" || os.Getenv("RAILWAY_ENVIRONMENT") != "":
		c.ClientIPHeader = "X-Real-IP"
	case os.Getenv("RENDER") != "":
		c.ClientIPHeader = "CF-Connecting-IP"
	}
	c.ClientIPHeader = env("CLIENT_IP_HEADER", c.ClientIPHeader)
	budget, err := strconv.ParseFloat(env("DAILY_CLAUDE_BUDGET_USD", "2"), 64)
	if err != nil || budget < 0 || budget != budget {
		return c, errors.New("DAILY_CLAUDE_BUDGET_USD must be a number, such as 2")
	}
	c.DailyClaudeBudget = budget
	c.OpenSignup = env("OPEN_SIGNUP", "false") == "true"
	mails, err := strconv.Atoi(env("DAILY_EMAIL_LIMIT", "50"))
	if err != nil {
		return c, errors.New("DAILY_EMAIL_LIMIT must be a number")
	}
	c.DailyEmailLimit = mails
	n, err := strconv.Atoi(env("DAILY_CLAUDE_LIMIT", "100"))
	if err != nil {
		return c, errors.New("DAILY_CLAUDE_LIMIT must be a number")
	}
	c.DailyClaudeLimit = n
	switch {
	case c.DatabaseURL == "":
		return c, errors.New("DATABASE_URL is required")
	case len(c.SessionSecret) < 32:
		return c, errors.New("SESSION_SECRET must be at least 32 characters")
	case c.OpenSignup:
	case len(c.SalesCode) < 8 || len(c.ApproveCode) < 8:
		return c, errors.New("SALES_ACCESS_CODE and APPROVER_ACCESS_CODE must be at least 8 characters, unless OPEN_SIGNUP is true")
	case c.SalesCode == c.ApproveCode:
		return c, errors.New("SALES_ACCESS_CODE and APPROVER_ACCESS_CODE must differ")
	}
	return c, nil
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	cfg, err := loadConfig()
	if err != nil {
		slog.Error("bad configuration", "error", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	store, err := openStore(ctx, cfg.DatabaseURL)
	if err != nil {
		slog.Error("database unavailable", "error", err)
		os.Exit(1)
	}
	defer store.db.Close()
	app := newApp(cfg, store)
	srv := &http.Server{Addr: ":" + cfg.Port, Handler: app.routes(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 60 * time.Second, IdleTimeout: 2 * time.Minute}
	go func() {
		slog.Info("listening", "port", cfg.Port, "url", cfg.BaseURL, "claude_key", app.writer.ready, "email", app.mailer.ready())
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server stopped", "error", err)
			stop()
		}
	}()
	<-ctx.Done()
	sctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	srv.Shutdown(sctx)
}
