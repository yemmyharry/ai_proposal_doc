package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/go-pdf/fpdf"
)

func TestMain(m *testing.M) {
	if os.Getenv("LOG") == "" {
		slog.SetDefault(slog.New(slog.DiscardHandler))
	}
	os.Exit(m.Run())
}

func textPDF(t *testing.T, text string) []byte {
	t.Helper()
	d := fpdf.New("P", "mm", "A4", "")
	d.AddPage()
	d.SetFont("Helvetica", "", 12)
	d.MultiCell(0, 6, text, "", "", false)
	var b bytes.Buffer
	if err := d.Output(&b); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestInternalFigureInsidePDFIsFlagged(t *testing.T) {
	h := setup(t)
	d := fullDraft()
	d["pricing"] = "The estimated cost is $12,000, or $10,500 if signed early."
	h.claude = func(string) (int, string) { return 200, aiMessage(d, "end_turn") }
	code, p := h.create(intake(), map[string][]byte{"call.pdf": textPDF(t, "Internal: we could go down to $10,500.")})
	if code != 200 {
		t.Fatal(p)
	}
	p = h.want(200, h.sales, "POST", "/api/proposals/"+p["id"].(string)+"/generate", nil)
	figs := p["unsupported_figures"].([]any)
	if len(figs) != 1 || figs[0].(map[string]any)["notes_only"] != true || p["has_unsearched_pdf"] != false {
		t.Fatalf("got %v, unsearched %v", figs, p["has_unsearched_pdf"])
	}
	// The PDF itself still reaches Claude, on this draft and on a copy.
	c := h.want(200, h.sales, "POST", "/api/proposals/"+p["id"].(string)+"/duplicate", nil)
	h.want(200, h.sales, "POST", "/api/proposals/"+c["id"].(string)+"/generate", nil)
	for i, b := range h.claudeBodies {
		if !strings.Contains(b, "JVBERi0") {
			t.Errorf("request %d has no PDF", i)
		}
		if !strings.Contains(b, "20 December 2026") {
			t.Errorf("request %d has a raw date", i)
		}
	}
	if pdfText([]byte("%PDF-1.4 damaged")) != "" {
		t.Error("damaged PDF gave text")
	}
}

func TestClaudeSpendingIsRecordedAndCapped(t *testing.T) {
	var u Usage
	u.add("claude-opus-5-6", anthropic.BetaUsage{InputTokens: 1_000_000, OutputTokens: 100_000})
	if u.Cost != 6 {
		t.Fatalf("cost %v", u.Cost)
	}
	h := setup(t)
	path := h.generated(intake())
	spent := func() float64 {
		day, _, err := h.app.store.ClaudeUsage(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return day
	}
	first := spent() // the stub reports one token each way
	if first <= 0 || first > 0.001 {
		t.Fatalf("spent %v", first)
	}
	// Failed requests cost money too.
	h.claude = func(string) (int, string) { return 200, aiMessage(fullDraft(), "max_tokens") }
	h.want(502, h.sales, "POST", path+"/generate", nil)
	if spent() <= first {
		t.Fatal("a failed request was not counted")
	}
	h.app.cfg.DailyClaudeBudget = 0
	if p := h.want(429, h.sales, "POST", path+"/generate", nil); !strings.Contains(p["error"].(string), "budget") {
		t.Fatal(p)
	}
	if p := h.want(200, h.sales, "GET", path, nil); p["generating"] != false {
		t.Fatal("a refused request left the proposal locked")
	}
}

func TestParallelRequestsCannotPassTheLimit(t *testing.T) {
	h := setup(t)
	paths := []string{}
	for range 6 {
		_, p := h.create(intake(), nil)
		paths = append(paths, "/api/proposals/"+p["id"].(string)+"/generate")
	}
	h.app.cfg.DailyClaudeLimit = 3
	var wg sync.WaitGroup
	var mu sync.Mutex
	got := map[int]int{}
	for _, p := range paths {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, _ := h.do(h.sales, "POST", p, nil)
			mu.Lock()
			got[code]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	if got[200] != 3 || got[429] != 3 || len(h.claudeBodies) != 3 {
		t.Fatalf("got %v with %d requests", got, len(h.claudeBodies))
	}
}

func TestListIsPagedAndSearchedOnTheServer(t *testing.T) {
	h := setup(t)
	name := fmt.Sprintf("Page%d", time.Now().UnixNano())
	for i := range 3 {
		in := intake()
		in["company_name"] = fmt.Sprintf("%s 100%% No%d", name, i)
		h.create(in, nil)
	}
	get := func(q string) map[string]any { return h.want(200, h.sales, "GET", "/api/proposals?"+q, nil) }
	p := get("limit=2&q=" + strings.ToLower(name))
	if len(p["items"].([]any)) != 2 || p["more"] != true || p["counts"].(map[string]any)["open"].(float64) < 3 {
		t.Fatalf("got %v", p["more"])
	}
	if p = get("q=" + name + "+100%25+no1"); len(p["items"].([]any)) != 1 || p["more"] != false {
		t.Fatalf("got %v", p["items"])
	}
	ref := p["items"].([]any)[0].(map[string]any)["ref"].(string)
	if p = get("q=" + ref + "+" + name); len(p["items"].([]any)) != 1 {
		t.Fatalf("reference %s not found", ref)
	}
	if p = get("tab=sent&q=" + name); len(p["items"].([]any)) != 0 {
		t.Fatal("draft listed as sent")
	}
	h.want(400, h.sales, "GET", "/api/proposals?tab=nope", nil)
	if l := h.want(200, h.sales, "GET", "/api/log?limit=1", nil); len(l["items"].([]any)) != 1 || l["more"] != true {
		t.Fatal("log is not paged")
	}
	for _, e := range h.want(200, h.sales, "GET", "/api/log?failed", nil)["items"].([]any) {
		if e.(map[string]any)["outcome"] != "failed" {
			t.Fatal("log filter is wrong")
		}
	}
}

func TestSignInLimitsArePerVisitor(t *testing.T) {
	h := setup(t)
	h.app.cfg.ClientIPHeader = "X-Real-IP"
	email := h.want(200, h.sales, "GET", "/api/me", nil)["user"].(map[string]any)["email"]
	try := func(ip, password string) int {
		b, _ := json.Marshal(map[string]any{"email": email, "password": password})
		req, _ := http.NewRequest("POST", h.url+"/api/login", bytes.NewReader(b))
		req.Header.Set("X-Real-IP", ip)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for range loginAttempts {
		if try("203.0.113.1", "wrong") != 401 {
			t.Fatal("wrong password accepted")
		}
	}
	if a, b := try("203.0.113.1", "long-password"), try("203.0.113.2", "long-password"); a != 429 || b != 204 {
		t.Fatalf("attacker got %d, colleague got %d", a, b)
	}
}

func TestCrossSiteRequestsAreRefused(t *testing.T) {
	h := setup(t)
	req, _ := http.NewRequest("POST", h.url+"/api/logout", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	if res, _ := http.DefaultClient.Do(req); res.StatusCode != 403 {
		t.Fatalf("cross-site request got %d", res.StatusCode)
	}
}

func TestAccounts(t *testing.T) {
	h := setup(t)
	form := func(email, password, role string) map[string]string {
		return map[string]string{"name": "Ada", "email": email, "password": password, "role": role}
	}
	h.want(403, h.guest, "POST", "/api/signup", form("a@koya.test", "long-password", roleSales)) // no invite code
	h.app.cfg.OpenSignup = true
	h.want(400, h.guest, "POST", "/api/signup", form("a@koya.test", "short", roleSales))
	h.want(400, h.guest, "POST", "/api/signup", form("a@koya.test", strings.Repeat("x", 73), roleSales))
	h.want(400, h.guest, "POST", "/api/signup", form("a@koya.test", "long-password", "admin"))
	h.want(204, h.guest, "POST", "/api/signup", form("A@Koya.test ", "long-password", roleSales))
	h.want(409, h.guest, "POST", "/api/signup", form("a@koya.test", "long-password", roleApprover))
	jar, _ := cookiejar.New(nil)
	ada := &http.Client{Jar: jar}
	h.want(204, ada, "POST", "/api/login", map[string]string{"email": "a@KOYA.test", "password": "long-password"})
	if raw := h.want(200, ada, "GET", "/api/me", nil)["_raw"].(string); strings.Contains(raw, "$2a$") {
		t.Fatal("password hash leaked")
	}

	// Reset: same answer for unknown emails, one use, and old sessions end.
	h.want(204, h.guest, "POST", "/api/forgot", map[string]string{"email": "nobody@koya.test"})
	h.want(204, h.guest, "POST", "/api/forgot", map[string]string{"email": "a@koya.test"})
	mail := func() string { h.mu.Lock(); defer h.mu.Unlock(); return strings.Join(h.mails, "") }
	for i := 0; mail() == "" && i < 100; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	_, token, ok := strings.Cut(mail(), "/reset#")
	if !ok || strings.Contains(mail(), "nobody") || strings.Contains(mail(), "attachment") {
		t.Fatalf("reset email: %s", mail())
	}
	token = token[:strings.IndexAny(token, "\\\"<")]
	h.want(400, h.guest, "POST", "/api/reset", map[string]string{"token": token + "x", "password": "new-password"})
	h.want(204, h.guest, "POST", "/api/reset", map[string]string{"token": token, "password": "new-password"})
	h.want(400, h.guest, "POST", "/api/reset", map[string]string{"token": token, "password": "other-password"})
	h.want(401, ada, "GET", "/api/me", nil)
	h.want(204, ada, "POST", "/api/login", map[string]string{"email": "a@koya.test", "password": "new-password"})

	// Switching an account off works at once.
	h.app.store.db.Exec(context.Background(), `UPDATE users SET active=false WHERE email='a@koya.test'`)
	h.want(401, ada, "GET", "/api/me", nil)
	h.want(401, ada, "POST", "/api/login", map[string]string{"email": "a@koya.test", "password": "new-password"})
}

func TestClientEmailCanChangeUntilSent(t *testing.T) {
	h := setup(t)
	path := h.approved()
	h.want(400, h.sales, "PUT", path+"/client-email", map[string]string{"email": "nope"})
	h.want(403, h.approver, "PUT", path+"/client-email", map[string]string{"email": "real@acme.test"})
	p := h.want(200, h.sales, "PUT", path+"/client-email", map[string]string{"email": "real@acme.test"})
	if p["status"] != "approved" || !hasEvent(p, "client_email_changed", "ok") {
		t.Fatalf("status %v", p["status"])
	}
	h.app.cfg.DailyEmailLimit = 0
	h.want(409, h.sales, "POST", path+"/send", nil)
	h.app.cfg.DailyEmailLimit = 1 << 30
	h.want(200, h.sales, "POST", path+"/send", nil)
	if len(h.mails) != 1 || !strings.Contains(h.mails[0], "real@acme.test") || strings.Contains(h.mails[0], "ada@acme.test") {
		t.Fatalf("mails %v", len(h.mails))
	}
	h.want(409, h.sales, "PUT", path+"/client-email", map[string]string{"email": "late@acme.test"})
}

func TestWritingByHandWithoutClaude(t *testing.T) {
	h := setup(t)
	in := intake()
	delete(in, "estimated_pricing")
	_, p := h.create(in, nil)
	path := "/api/proposals/" + p["id"].(string)
	p = h.want(200, h.sales, "POST", path+"/by-hand", nil)
	if len(p["sections"].([]any)) != 6 || !strings.Contains(section(p, "timeline"), "6 weeks") || !strings.Contains(section(p, "pricing"), "[TO CONFIRM") || len(h.claudeBodies) != 0 {
		t.Fatal(p["sections"])
	}
	h.want(409, h.sales, "POST", path+"/submit", nil)
	h.want(409, h.sales, "POST", path+"/by-hand", nil) // never overwrites a draft
	h.want(200, h.sales, "PUT", path+"/sections/pricing", map[string]string{"content": "$12,000."})
	h.want(200, h.sales, "PUT", path+"/sections/proposed_solution", map[string]string{"content": "A portal."})
	h.want(200, h.sales, "POST", path+"/submit", nil)
}

func TestPublicAddress(t *testing.T) {
	for _, k := range []string{"APP_BASE_URL", "RENDER_EXTERNAL_URL", "RAILWAY_PUBLIC_DOMAIN"} {
		t.Setenv(k, "")
	}
	if u := publicURL("8080"); u != "http://localhost:8080" {
		t.Fatal(u)
	}
	os.Setenv("RAILWAY_PUBLIC_DOMAIN", "koya.up.railway.app")
	if u := publicURL("8080"); u != "https://koya.up.railway.app" {
		t.Fatal(u)
	}
	os.Setenv("APP_BASE_URL", "https://proposals.koya.test/")
	if u := publicURL("8080"); u != "https://proposals.koya.test" {
		t.Fatal(u)
	}
	// A server that only knows "localhost" must not email that link to a client.
	h := setup(t)
	path := h.approved()
	h.app.cfg.BaseURL = "http://localhost:8080"
	req, _ := http.NewRequest("POST", h.url+path+"/send", strings.NewReader("{}"))
	req.Host = "proposals.koya.test"
	for _, c := range h.sales.Jar.Cookies(req.URL) {
		req.AddCookie(c)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 409 || len(h.mails) != 0 {
		t.Fatalf("got %d and %d emails", res.StatusCode, len(h.mails))
	}
}

func TestPanicIsContained(t *testing.T) {
	h := setup(t)
	path := h.generated(intake())
	h.app.render = func(*Proposal, bool) ([]byte, error) { panic("boom") }
	h.want(500, h.sales, "GET", path+"/pdf", nil)
	h.want(200, h.sales, "GET", path, nil)
}

// Run with LOAD_TEST=1. It fills a throwaway database, so it is off by default.
func TestLoad(t *testing.T) {
	if os.Getenv("LOAD_TEST") == "" {
		t.Skip("LOAD_TEST is not set")
	}
	h := setup(t)
	ctx := context.Background()
	if _, err := h.app.store.db.Exec(ctx, `INSERT INTO proposals (share_token, intake, created_by, updated_at)
		SELECT gen_random_uuid()::text, jsonb_build_object('company_name','Company '||i,'client_name','Client '||i,'salesperson_name','Tola','client_needs_summary',repeat('x',500)), 'load', now() - i * interval '1 minute'
		FROM generate_series(1,50000) i`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.app.store.db.Exec(ctx, `INSERT INTO events (proposal_id, type, outcome, actor, role)
		SELECT id, 'created', 'ok', 'load', 'salesperson' FROM proposals, generate_series(1,5) WHERE created_by='load'`); err != nil {
		t.Fatal(err)
	}
	h.app.store.db.Exec(ctx, `ANALYZE`)
	path := h.generated(intake())
	for _, u := range []string{"/api/proposals", "/api/proposals?q=company+4999", "/api/log", path, path + "/pdf"} {
		const users, each = 50, 10
		var wg sync.WaitGroup
		var mu sync.Mutex
		var all []time.Duration
		var bad error
		start := time.Now()
		for range users {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for range each {
					s := time.Now()
					req, _ := http.NewRequest("GET", h.url+u, nil)
					res, err := h.sales.Do(req)
					if err == nil {
						bytes.NewBuffer(nil).ReadFrom(res.Body)
						res.Body.Close()
						if res.StatusCode != 200 {
							err = errors.New(res.Status)
						}
					}
					mu.Lock()
					all = append(all, time.Since(s))
					if err != nil {
						bad = err
					}
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if bad != nil {
			t.Errorf("%s: %v", u, bad)
		}
		var sum, worst time.Duration
		for _, d := range all {
			sum += d
			worst = max(worst, d)
		}
		t.Logf("%-45.45s %4.0f req/s  average %v  slowest %v", u, float64(len(all))/time.Since(start).Seconds(), (sum / time.Duration(len(all))).Round(time.Millisecond), worst.Round(time.Millisecond))
	}
}
