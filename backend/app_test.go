package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// These tests run the real server and a real Postgres. Claude and Brevo are
// stubbed over HTTP, so failures can be forced and nothing leaves the machine.
//
//	TEST_DATABASE_URL=postgres://localhost/koya_proposals_test go test ./...

type harness struct {
	t                      *testing.T
	app                    *App
	url                    string
	sales, approver, guest *http.Client
	mu                     sync.Mutex
	claude                 func(body string) (int, string)
	brevo                  func(body string) (int, string)
	claudeBodies, mails    []string
}

func aiMessage(v any, stop string) string {
	text, _ := json.Marshal(v)
	b, _ := json.Marshal(map[string]any{"id": "msg_test", "type": "message", "role": "assistant", "model": "claude-opus-5-6",
		"stop_reason": stop, "content": []any{map[string]any{"type": "text", "text": string(text)}}, "usage": map[string]any{"input_tokens": 1, "output_tokens": 1}})
	return string(b)
}

func fullDraft() map[string]any {
	return map[string]any{
		"introduction":      "Thank you, Ada. Acme Foods wants to stop retyping orders.",
		"proposed_solution": "### Project Scope\n\nOrder intake.\n\n### Recommended Approach\n\nStart with a **pilot**.",
		"deliverables":      "You will receive:\n\n- An order portal\n- Staff training",
		"timeline":          "We estimate 6 weeks.",
		"pricing":           "The estimated cost is $12,000.",
		"next_steps":        "If you are happy, we will send an agreement.",
		"gaps":              []any{}, "material_used": []any{},
	}
}

func setup(t *testing.T) *harness {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	h := &harness{t: t}
	h.claude = func(string) (int, string) { return 200, aiMessage(fullDraft(), "end_turn") }
	h.brevo = func(string) (int, string) { return 201, `{"messageId":"<m1@test>"}` }
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		h.mu.Lock()
		defer h.mu.Unlock()
		var code int
		var out string
		if strings.HasPrefix(r.URL.Path, "/v1/messages") {
			h.claudeBodies = append(h.claudeBodies, string(b))
			code, out = h.claude(string(b))
		} else {
			h.mails = append(h.mails, string(b))
			code, out = h.brevo(string(b))
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("x-should-retry", "false")
		w.WriteHeader(code)
		io.WriteString(w, out)
	}))
	t.Cleanup(stub.Close)
	t.Setenv("ANTHROPIC_BASE_URL", stub.URL)
	store, err := openStore(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.db.Close)
	if _, err := store.db.Exec(context.Background(), `DELETE FROM login_failures; DELETE FROM users; DELETE FROM claude_calls`); err != nil {
		t.Fatal(err)
	}
	h.app = newApp(Config{BaseURL: "http://app.test", SessionSecret: strings.Repeat("s", 32), SalesCode: "sales-code", ApproveCode: "approve-code",
		AnthropicKey: "test", Model: "claude-opus-5-6", BrevoKey: "test", BrevoURL: stub.URL + "/mail", EmailFrom: "sales@koya.test", DailyClaudeLimit: 1 << 30, DailyClaudeBudget: 1e9, DailyEmailLimit: 1 << 30}, store)
	srv := httptest.NewServer(h.app.routes())
	t.Cleanup(srv.Close)
	h.url = srv.URL
	h.sales, h.approver, h.guest = h.login("Tola", roleSales, "sales-code"), h.login("Mide", roleApprover, "approve-code"), &http.Client{}
	return h
}

func (h *harness) login(name, role, code string) *http.Client {
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	email := fmt.Sprintf("u%d@koya.test", time.Now().UnixNano())
	if got, body := h.do(c, "POST", "/api/signup", map[string]string{"name": name, "email": email, "password": "long-password", "role": role, "code": code}); got != 204 {
		h.t.Fatalf("signup: %d %v", got, body)
	}
	return c
}

func (h *harness) do(c *http.Client, method, path string, in any) (int, map[string]any) {
	h.t.Helper()
	b, _ := json.Marshal(in)
	req, _ := http.NewRequest(method, h.url+path, bytes.NewReader(b))
	res, err := c.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	out := map[string]any{"_raw": string(raw)}
	json.Unmarshal(raw, &out)
	return res.StatusCode, out
}

func (h *harness) want(code int, c *http.Client, method, path string, in any) map[string]any {
	h.t.Helper()
	got, out := h.do(c, method, path, in)
	if got != code {
		h.t.Fatalf("%s %s: got %d, want %d: %v", method, path, got, code, out["_raw"])
	}
	return out
}

func intake() map[string]string {
	return map[string]string{"client_name": "Ada Obi", "client_email": "ada@acme.test", "company_name": "Acme Foods", "date_of_call": "2026-12-20",
		"salesperson_name": "Tola", "client_needs_summary": "Orders are retyped by hand.", "project_scope": "Order portal", "goals_and_objectives": "Less manual work",
		"recommended_services": "Portal, training", "proposed_timeline": "6 weeks", "estimated_pricing": "$12k"}
}

func (h *harness) create(in map[string]string, files map[string][]byte) (int, map[string]any) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	b, _ := json.Marshal(in)
	mw.WriteField("intake", string(b))
	for n, d := range files {
		f, _ := mw.CreateFormFile("files", n)
		f.Write(d)
	}
	mw.Close()
	res, err := h.sales.Post(h.url+"/api/proposals", mw.FormDataContentType(), &buf)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	out := map[string]any{}
	json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func (h *harness) generated(in map[string]string) string {
	h.t.Helper()
	code, p := h.create(in, nil)
	if code != 200 {
		h.t.Fatalf("create: %d %v", code, p)
	}
	path := "/api/proposals/" + p["id"].(string)
	h.want(200, h.sales, "POST", path+"/generate", nil)
	return path
}

func (h *harness) approved() string {
	h.t.Helper()
	path := h.generated(intake())
	p := h.want(200, h.sales, "POST", path+"/submit", nil)
	h.want(200, h.approver, "POST", path+"/approve", map[string]any{"version": p["version"]})
	return path
}

func section(p map[string]any, key string) string {
	for _, s := range p["sections"].([]any) {
		if m := s.(map[string]any); m["key"] == key {
			return m["content"].(string)
		}
	}
	return ""
}

func hasEvent(p map[string]any, typ, outcome string) bool {
	for _, e := range p["events"].([]any) {
		if m := e.(map[string]any); m["type"] == typ && m["outcome"] == outcome {
			return true
		}
	}
	return false
}

func TestNormalFlowThroughDeliveryAndLog(t *testing.T) {
	h := setup(t)
	path := h.generated(intake())
	p := h.want(200, h.sales, "GET", path, nil)
	if len(p["sections"].([]any)) != 6 || len(p["blockers"].([]any)) != 0 || len(p["unsupported_figures"].([]any)) != 0 {
		t.Fatalf("unexpected draft: %v", p["_raw"])
	}
	p = h.want(200, h.sales, "POST", path+"/submit", nil)
	p = h.want(200, h.approver, "POST", path+"/approve", map[string]any{"version": p["version"]})
	link := strings.TrimPrefix(p["client_link"].(string), "http://app.test/p/")
	pub := h.want(200, h.guest, "GET", "/api/public/"+link, nil)
	for _, private := range []string{"ada@acme.test", "Mide", "events", "gaps"} {
		if strings.Contains(pub["_raw"].(string), private) {
			t.Fatalf("client view leaks %q", private)
		}
	}
	pdf := h.want(200, h.guest, "GET", "/api/public/"+link+"/pdf", nil)["_raw"].(string)
	if !strings.HasPrefix(pdf, "%PDF-") {
		t.Fatal("client PDF is not a PDF")
	}
	p = h.want(200, h.sales, "POST", path+"/send", map[string]any{"version": p["version"]})
	if p["status"] != "sent" || p["delivery_ref"] != "<m1@test>" || !hasEvent(p, "sent", "ok") {
		t.Fatalf("not recorded as sent: %v", p["_raw"])
	}
	if len(h.mails) != 1 || !strings.Contains(h.mails[0], "ada@acme.test") || !strings.Contains(h.mails[0], "http://app.test/p/"+link) || !strings.Contains(h.mails[0], "JVBERi") {
		t.Fatal("email is missing the recipient, link or PDF")
	}
	h.want(409, h.sales, "POST", path+"/send", nil)
	if len(h.mails) != 1 {
		t.Fatal("sent twice")
	}
	if csv := h.want(200, h.sales, "GET", "/api/log.csv", nil)["_raw"].(string); !strings.Contains(csv, p["ref"].(string)) {
		t.Fatal("proposal missing from the central log")
	}
}

func TestMissingInformation(t *testing.T) {
	h := setup(t)
	in := intake()
	in["client_needs_summary"] = " "
	if code, _ := h.create(in, nil); code != 400 {
		t.Fatalf("required field accepted: %d", code)
	}
	in = intake()
	in["estimated_pricing"], in["client_email"] = "", ""
	d := fullDraft() // Claude invents a price and forgets the marker
	d["gaps"] = []any{map[string]string{"section": "pricing", "question": "What is the price?"}}
	h.claude = func(string) (int, string) { return 200, aiMessage(d, "end_turn") }
	path := h.generated(in)
	p := h.want(200, h.sales, "GET", path, nil)
	if !strings.Contains(section(p, "pricing"), "[TO CONFIRM") || len(p["unsupported_figures"].([]any)) != 1 || len(p["blockers"].([]any)) != 2 {
		t.Fatalf("gap not surfaced: %v", p["_raw"])
	}
	if !strings.Contains(h.claudeBodies[0], "left these fields blank: client_email; estimated_pricing;") {
		t.Fatal("Claude was not told what is blank")
	}
	h.want(409, h.sales, "POST", path+"/submit", nil)
	h.want(200, h.sales, "PUT", path+"/sections/pricing", map[string]string{"content": "The estimated cost is $9,000."})
	in["client_email"], in["estimated_pricing"] = "ada@acme.test", "$9,000"
	p = h.want(200, h.sales, "PUT", path+"/intake", map[string]any{"intake": in})
	if len(p["gaps"].([]any)) != 0 || len(p["unsupported_figures"].([]any)) != 0 {
		t.Fatal("gap still open after a person filled it")
	}
	h.want(200, h.sales, "POST", path+"/submit", nil)
}

func TestSupportingMaterialReachesClaude(t *testing.T) {
	h := setup(t)
	var docx bytes.Buffer
	zw := zip.NewWriter(&docx)
	f, _ := zw.Create("word/document.xml")
	io.WriteString(f, `<w:document xmlns:w="x"><w:p><w:r><w:t>They use SAP &amp; 40 depots</w:t></w:r></w:p></w:document>`)
	zw.Close()
	code, p := h.create(intake(), map[string][]byte{"call.docx": docx.Bytes(), "deck.pdf": []byte("%PDF-1.4 x"), "notes.txt": []byte("Peak is December")})
	if code != 200 || len(p["materials"].([]any)) != 3 {
		t.Fatalf("create: %d %v", code, p)
	}
	h.want(200, h.sales, "POST", "/api/proposals/"+p["id"].(string)+"/generate", nil)
	for _, s := range []string{"They use SAP", "40 depots", "Peak is December", "application/pdf", "deck.pdf"} {
		if !strings.Contains(h.claudeBodies[0], s) {
			t.Fatalf("Claude did not receive %q", s)
		}
	}
	for name, data := range map[string]string{"x.exe": "MZ", "fake.pdf": "hello", "bad.docx": "nope", "empty.txt": ""} {
		if code, _ := h.create(intake(), map[string][]byte{name: []byte(data)}); code != 400 {
			t.Fatalf("%s accepted: %d", name, code)
		}
	}
}

func TestSectionRegenerationKeepsTheRest(t *testing.T) {
	h := setup(t)
	path := h.generated(intake())
	h.want(200, h.sales, "PUT", path+"/sections/introduction", map[string]string{"content": "My own introduction."})
	h.claude = func(string) (int, string) {
		return 200, aiMessage(map[string]any{"content": "We estimate 6 weeks, starting with a pilot.", "gaps": []any{}}, "end_turn")
	}
	before := h.want(200, h.sales, "GET", path, nil)
	after := h.want(200, h.sales, "POST", path+"/sections/timeline/regenerate", map[string]any{"version": before["version"], "instruction": "Mention the pilot"})
	for _, d := range sectionDefs {
		changed := section(before, d.Key) != section(after, d.Key)
		if changed != (d.Key == "timeline") {
			t.Fatalf("%s changed=%v", d.Key, changed)
		}
	}
	last := h.claudeBodies[len(h.claudeBodies)-1]
	if !strings.Contains(last, "My own introduction.") || !strings.Contains(last, "Mention the pilot") {
		t.Fatal("Claude did not see the edits or the instruction")
	}
	if revs := h.want(200, h.sales, "GET", path+"/sections/timeline/revisions", nil)["_raw"].(string); !strings.Contains(revs, "We estimate 6 weeks.") {
		t.Fatal("previous version lost")
	}
	h.want(409, h.sales, "PUT", path+"/sections/timeline", map[string]any{"version": before["version"], "content": "stale"})
}

func TestNothingReachesTheClientBeforeApproval(t *testing.T) {
	h := setup(t)
	path := h.generated(intake())
	id := strings.TrimPrefix(path, "/api/proposals/")
	stored, _ := h.app.store.Get(context.Background(), id)
	locked := func(stage string) {
		t.Helper()
		h.want(409, h.sales, "POST", path+"/send", nil)
		h.want(409, h.sales, "POST", path+"/mark-delivered", map[string]string{"note": "x"})
		h.want(404, h.guest, "GET", "/api/public/"+stored.ShareToken, nil)
		h.want(404, h.guest, "GET", "/api/public/"+stored.ShareToken+"/pdf", nil)
		if len(h.mails) != 0 {
			t.Fatal("email went out during " + stage)
		}
	}
	locked("draft")
	p := h.want(200, h.sales, "POST", path+"/submit", nil)
	locked("review")
	h.want(403, h.sales, "POST", path+"/approve", map[string]any{"version": p["version"]})
	h.want(401, h.guest, "POST", path+"/approve", map[string]any{"version": p["version"]})
	h.want(403, h.approver, "POST", path+"/send", nil)
	h.want(409, h.approver, "POST", path+"/approve", map[string]any{"version": 1})
	h.want(409, h.sales, "PUT", path+"/sections/pricing", map[string]string{"content": "changed under review"})
	h.want(400, h.approver, "POST", path+"/request-changes", nil)
	h.want(200, h.approver, "POST", path+"/request-changes", map[string]any{"note": "Shorter please"})
	locked("changes requested")
	p = h.want(200, h.sales, "POST", path+"/submit", nil)
	h.want(200, h.approver, "POST", path+"/approve", map[string]any{"version": p["version"]})
	h.want(200, h.guest, "GET", "/api/public/"+stored.ShareToken, nil)
	h.want(409, h.sales, "PUT", path+"/sections/pricing", map[string]string{"content": "changed after approval"})
	h.want(200, h.sales, "POST", path+"/reopen", nil)
	locked("reopened")
	if _, err := h.app.store.db.Exec(context.Background(), `UPDATE proposals SET status='sent' WHERE id=$1`, id); err == nil {
		t.Fatal("database allowed an unapproved proposal to be marked sent")
	}
}

func TestClaudeFailures(t *testing.T) {
	h := setup(t)
	_, p := h.create(intake(), nil)
	path := "/api/proposals/" + p["id"].(string)
	apiErr := `{"type":"error","error":{"type":"x","message":"x"}}`
	for _, c := range []struct {
		code       int
		body, want string
	}{
		{400, `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`, "out of credit"}, {402, apiErr, "out of credit"},
		{401, apiErr, "ANTHROPIC_API_KEY"}, {429, apiErr, "rate limit"}, {529, apiErr, "temporarily unavailable"},
		{200, aiMessage(fullDraft(), "max_tokens"), "cut off"}, {200, aiMessage(nil, "refusal"), "declined"},
		{200, aiMessage(nil, "schema_enforcement_failed"), "structure"}, {200, aiMessage(map[string]any{"introduction": "x"}, "end_turn"), "missing"},
	} {
		h.claude = func(string) (int, string) { return c.code, c.body }
		out := h.want(502, h.sales, "POST", path+"/generate", nil)
		if !strings.Contains(out["error"].(string), c.want) || out["request_id"] == "" {
			t.Fatalf("unclear error for %d: %v", c.code, out)
		}
		p = h.want(200, h.sales, "GET", path, nil)
		if p["generating"] != false || !strings.Contains(p["last_error"].(string), c.want) || !hasEvent(p, "generated", "failed") {
			t.Fatalf("failure not recorded: %v", p["_raw"])
		}
	}
	h.claude = func(string) (int, string) { return 200, aiMessage(fullDraft(), "end_turn") }
	if p = h.want(200, h.sales, "POST", path+"/generate", nil); p["last_error"] != "" {
		t.Fatal("retry did not clear the error")
	}
	h.app.cfg.DailyClaudeLimit = 0
	h.want(429, h.sales, "POST", path+"/generate", nil)
}

func TestDocumentFailureBlocksApproval(t *testing.T) {
	h := setup(t)
	path := h.generated(intake())
	p := h.want(200, h.sales, "POST", path+"/submit", nil)
	h.app.render = func(*Proposal, bool) ([]byte, error) { return nil, errors.New("font missing") }
	out := h.want(502, h.approver, "POST", path+"/approve", map[string]any{"version": p["version"]})
	if !strings.Contains(out["error"].(string), "font missing") {
		t.Fatalf("unclear: %v", out)
	}
	p = h.want(200, h.approver, "GET", path, nil)
	if p["status"] != "in_review" || !hasEvent(p, "approved", "failed") {
		t.Fatalf("approved without a document: %v", p["_raw"])
	}
}

func TestEmailFailureAndManualDelivery(t *testing.T) {
	h := setup(t)
	path := h.approved()
	h.brevo = func(string) (int, string) { return 400, `{"message":"sender not verified"}` }
	if out := h.want(502, h.sales, "POST", path+"/send", nil); !strings.Contains(out["error"].(string), "sender not verified") {
		t.Fatalf("unclear: %v", out)
	}
	h.brevo = func(string) (int, string) { return 503, `` }
	if out := h.want(502, h.sales, "POST", path+"/send", nil); !strings.Contains(out["error"].(string), "may or may not") {
		t.Fatalf("ambiguous delivery not explained: %v", out)
	}
	h.app.mailer.key = ""
	h.want(502, h.sales, "POST", path+"/send", nil)
	p := h.want(200, h.sales, "GET", path, nil)
	if p["status"] != "approved" || p["sending"] != false || !hasEvent(p, "sent", "failed") {
		t.Fatalf("failure not recorded: %v", p["_raw"])
	}
	p = h.want(200, h.sales, "POST", path+"/mark-delivered", map[string]string{"note": "Shared the link on WhatsApp"})
	if p["status"] != "sent" || p["delivered_via"] != "manual" {
		t.Fatalf("manual delivery: %v", p["_raw"])
	}
}

// Breaks logging for real, using a trigger limited to this test's proposal.
func TestLoggingFailure(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	breakLog := func(id string) func() {
		t.Helper()
		if _, err := h.app.store.db.Exec(ctx, `CREATE OR REPLACE FUNCTION test_break_log() RETURNS trigger AS $$ BEGIN
			IF NEW.proposal_id::text = TG_ARGV[0] THEN RAISE EXCEPTION 'log unavailable'; END IF; RETURN NEW; END $$ LANGUAGE plpgsql;
			CREATE OR REPLACE TRIGGER test_break BEFORE INSERT ON events FOR EACH ROW EXECUTE FUNCTION test_break_log('`+id+`')`); err != nil {
			t.Fatal(err)
		}
		return func() { h.app.store.db.Exec(ctx, `DROP TRIGGER IF EXISTS test_break ON events`) }
	}
	path := h.approved()
	draft := h.generated(intake())
	fix := breakLog(strings.TrimPrefix(draft, "/api/proposals/"))
	h.want(500, h.sales, "POST", draft+"/submit", nil)
	fix()
	if p := h.want(200, h.sales, "GET", draft, nil); p["status"] != "draft" {
		t.Fatal("status changed without a log entry")
	}
	fix = breakLog(strings.TrimPrefix(path, "/api/proposals/"))
	out := h.want(500, h.sales, "POST", path+"/send", nil)
	fix()
	if !strings.Contains(out["error"].(string), "Do not send it again") || len(h.mails) != 1 {
		t.Fatalf("unclear: %v", out)
	}
	h.want(409, h.sales, "POST", path+"/send", nil) // still claimed, so no duplicate
	h.want(200, h.sales, "POST", path+"/mark-delivered", map[string]string{"note": "Email went out, log failed"})
}

func TestAccess(t *testing.T) {
	h := setup(t)
	h.want(401, h.guest, "GET", "/api/proposals", nil)
	h.want(403, h.guest, "POST", "/api/signup", map[string]string{"name": "x", "email": "x@koya.test", "password": "long-password", "role": roleApprover, "code": "sales-code"})
	h.want(404, h.sales, "GET", "/api/proposals/not-a-uuid", nil)
	req, _ := http.NewRequest("GET", h.url+"/api/me", nil)
	req.AddCookie(&http.Cookie{Name: cookieName, Value: "00000000-0000-0000-0000-000000000000.99999999999.forged"})
	if res, _ := http.DefaultClient.Do(req); res.StatusCode != 401 {
		t.Fatal("forged session accepted")
	}
}

func TestFiguresAndPDFText(t *testing.T) {
	p := &Proposal{Intake: Intake{EstimatedPricing: "₦2.5m, 10% deposit", ClientName: "Ọlá 😀", CompanyName: "Ünïted"},
		Sections: []Section{{Key: "pricing", Title: "Pricing", Content: "₦2,500,000 with 10% upfront, then $900 😀 and 15%.\n\n- **Bold** item\n1. One"}}}
	got := unsupportedFigures(p)
	if len(got) != 2 || got[0].Figure != "$900" || got[1].Figure != "15%" {
		t.Fatalf("got %v", got)
	}
	if b, err := renderPDF(p, true); err != nil || !bytes.HasPrefix(b, []byte("%PDF-")) {
		t.Fatalf("pdf: %v", err)
	}
	if csvSafe("=HYPERLINK(1)") != "'=HYPERLINK(1)" {
		t.Fatal("formula not escaped")
	}
}

func TestIntakeChangeMarksSectionsOutdated(t *testing.T) {
	h := setup(t)
	path := h.generated(intake())
	in := intake()
	in["estimated_pricing"], in["goals_and_objectives"] = "$15,000", "Grow"
	p := h.want(200, h.sales, "PUT", path+"/intake", map[string]any{"intake": in})
	out := p["outdated"].(map[string]any)
	if len(out) != 3 || out["pricing"] == nil || out["introduction"] == nil || out["proposed_solution"] == nil {
		t.Fatalf("outdated: %v", out)
	}
	if len(p["unsupported_figures"].([]any)) != 1 {
		t.Fatal("the old price was not flagged")
	}
	p = h.want(200, h.sales, "PUT", path+"/sections/pricing", map[string]string{"content": "The cost is $15,000."})
	if out = p["outdated"].(map[string]any); len(out) != 2 || out["pricing"] != nil {
		t.Fatalf("editing did not clear the mark: %v", out)
	}
	if p = h.want(200, h.sales, "POST", path+"/generate", nil); len(p["outdated"].(map[string]any)) != 0 {
		t.Fatal("a full rewrite did not clear the marks")
	}
	in["date_of_call"] = "2999-01-01"
	h.want(400, h.sales, "PUT", path+"/intake", map[string]any{"intake": in})
}

func TestSubmitterCannotApprove(t *testing.T) {
	h := setup(t)
	path := h.generated(intake())
	p := h.want(200, h.sales, "POST", path+"/submit", nil)
	// One person who was moved to the approver role is still the same person.
	if _, err := h.app.store.db.Exec(context.Background(), `UPDATE users SET role='approver', name='Someone Else' WHERE id=$1`, p["submitted_by_id"]); err != nil {
		t.Fatal(err)
	}
	h.want(403, h.sales, "POST", path+"/approve", map[string]any{"version": p["version"]})
	h.want(200, h.approver, "POST", path+"/approve", map[string]any{"version": p["version"]})
}

func TestDuplicateArchiveAndLink(t *testing.T) {
	h := setup(t)
	path := h.approved()
	stored, _ := h.app.store.Get(context.Background(), strings.TrimPrefix(path, "/api/proposals/"))
	pub := "/api/public/" + stored.ShareToken
	copied := h.want(200, h.sales, "POST", path+"/duplicate", nil)
	if copied["status"] != "draft" || copied["approved_by"] != "" || copied["id"] == stored.ID || len(copied["sections"].([]any)) != 6 {
		t.Fatalf("bad copy: %v", copied["_raw"])
	}
	h.want(403, h.approver, "POST", path+"/link", map[string]any{"disabled": true})
	h.want(200, h.sales, "POST", path+"/link", map[string]any{"disabled": true})
	h.want(404, h.guest, "GET", pub, nil)
	h.want(404, h.guest, "GET", pub+"/pdf", nil)
	h.want(409, h.sales, "POST", path+"/send", nil)
	h.want(200, h.sales, "POST", path+"/link", map[string]any{"disabled": false})
	h.want(200, h.guest, "GET", pub, nil)
	h.want(200, h.sales, "POST", path+"/archive", map[string]any{"archived": true})
	h.want(404, h.guest, "GET", pub, nil)
	for _, a := range []string{"send", "reopen", "mark-delivered"} {
		h.want(409, h.sales, "POST", path+"/"+a, map[string]string{"note": "x"})
	}
	if len(h.mails) != 0 {
		t.Fatal("an archived or unlinked proposal was sent")
	}
	h.want(200, h.sales, "POST", path+"/archive", map[string]any{"archived": false})
	h.want(200, h.sales, "POST", path+"/send", nil)
}

func TestInterruptedWorkIsExplainedAndCanBeRetried(t *testing.T) {
	h := setup(t)
	path := h.generated(intake())
	stale := func(col string) map[string]any {
		if _, err := h.app.store.db.Exec(context.Background(), `UPDATE proposals SET `+col+`=now() - interval '1 hour' WHERE id=$1`, strings.TrimPrefix(path, "/api/proposals/")); err != nil {
			t.Fatal(err)
		}
		return h.want(200, h.sales, "GET", path, nil)
	}
	if p := stale("generating_at"); p["generating"] != false || !strings.Contains(p["last_error"].(string), "interrupted") {
		t.Fatalf("not explained: %v", p["last_error"])
	}
	if p := h.want(200, h.sales, "POST", path+"/generate", nil); p["last_error"] != "" {
		t.Fatal("retry did not clear it")
	}
	if p := stale("sending_at"); !strings.Contains(p["last_error"].(string), "Brevo") {
		t.Fatalf("not explained: %v", p["last_error"])
	}
}

func TestContentChecks(t *testing.T) {
	for s, want := range map[string]bool{"[TO CONFIRM: x]": true, "[ to confirm ]": true, "Price: TBD": true, "{{client_name}}": true, "[insert date]": true, "Costs $XXX": true,
		"We will confirm the date.": false, "[1] A note": false, "Size XXL": false} {
		if hasPlaceholder(s) != want {
			t.Errorf("hasPlaceholder(%q) = %v", s, !want)
		}
	}
	if got := unprintable("Ọlá ₦5 – “ok” é"); got != "" {
		t.Errorf("printable text rejected: %q", got)
	}
	if got := unprintable("a 你 😀 שלום"); !strings.Contains(got, "你") || !strings.Contains(got, "😀") || !strings.Contains(got, "ש") {
		t.Errorf("got %q", got)
	}
	p := &Proposal{Intake: Intake{EstimatedPricing: "$12,000"}, Materials: []Material{{Text: "Internal: can go to $10,500. 30% growth"}},
		Sections: []Section{{Key: "pricing", Content: "$12,000, or $10,500. 30% and $7."}}}
	if got := unsupportedFigures(p); len(got) != 2 || !got[0].NotesOnly || got[1].NotesOnly {
		t.Errorf("got %+v", got)
	}
	big := Material{Size: 5 << 20}
	if checkTotal([]Material{big, big, big}) != nil || checkTotal([]Material{big, big}, []Material{big, {Size: 1}}) == nil {
		t.Error("total size limit is wrong")
	}
	if _, err := readMaterial("a.pdf", []byte("%PDF-1.4 /Encrypt 5 0 R")); err == nil || !strings.Contains(err.Error(), "password") {
		t.Errorf("locked PDF: %v", err)
	}
}
