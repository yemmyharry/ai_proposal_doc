package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type App struct {
	cfg    Config
	store  *Store
	writer *Writer
	mailer *Mailer
	render func(*Proposal, bool) ([]byte, error)
}

func newApp(cfg Config, s *Store) *App {
	return &App{cfg: cfg, store: s, writer: newWriter(cfg), mailer: newMailer(cfg), render: renderPDF}
}

type apiError struct {
	status int
	msg    string
}

func (e *apiError) Error() string { return e.msg }

func badRequest(f string, a ...any) error { return &apiError{400, fmt.Sprintf(f, a...)} }
func forbidden(f string, a ...any) error  { return &apiError{403, fmt.Sprintf(f, a...)} }
func notFound(f string, a ...any) error   { return &apiError{404, fmt.Sprintf(f, a...)} }
func conflict(f string, a ...any) error   { return &apiError{409, fmt.Sprintf(f, a...)} }
func upstream(err error) error            { return &apiError{502, err.Error()} }

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// safePath keeps client links out of the server log: whoever has one can open the proposal.
func safePath(r *http.Request) string {
	for _, pre := range []string{"/api/public/", "/p/"} {
		if strings.HasPrefix(r.URL.Path, pre) {
			return pre + "…"
		}
	}
	return r.URL.Path
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (s *statusWriter) WriteHeader(c int) {
	if s.code == 0 {
		s.code = c
	}
	s.ResponseWriter.WriteHeader(c)
}
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

type handler func(http.ResponseWriter, *http.Request) error

func (a *App) wrap(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				slog.Error("panic", "path", safePath(r), "error", fmt.Sprint(v), "stack", string(debug.Stack()), "request_id", requestID(r.Context()))
				writeJSON(w, 500, map[string]string{"error": "Something went wrong on the server.", "request_id": requestID(r.Context())})
			}
		}()
		err := h(w, r)
		if err == nil {
			return
		}
		code, msg := 500, "Something went wrong on the server. Nothing was changed."
		var ae *apiError
		var big *http.MaxBytesError
		switch {
		case errors.As(err, &ae):
			code, msg = ae.status, ae.msg
		case errors.As(err, &big):
			code, msg = 413, "The upload is too large."
		default:
			slog.Error("request failed", "method", r.Method, "path", safePath(r), "error", err, "request_id", requestID(r.Context()))
		}
		writeJSON(w, code, map[string]string{"error": msg, "request_id": requestID(r.Context())})
	}
}

// auth requires a signed-in user. With a role, only that role may act, and an
// attempt by anyone else is logged against the proposal.
func (a *App) auth(role string, h handler) http.HandlerFunc {
	return a.wrap(func(w http.ResponseWriter, r *http.Request) error {
		who, ok, err := a.session(r)
		if err != nil {
			return err
		}
		if !ok {
			return &apiError{401, "Sign in to continue."}
		}
		r = r.WithContext(context.WithValue(r.Context(), keyActor, who))
		if role != "" && who.Role != role {
			err := forbidden("Only %s can do this. You are signed in as %s.", map[string]string{roleSales: "a salesperson", roleApprover: "an approver"}[role], who.Role)
			if id := r.PathValue("id"); id != "" {
				if _, gerr := a.store.Get(r.Context(), id); gerr == nil {
					a.store.Fail(r.Context(), who, id, "permission_denied", fmt.Errorf("%s %s", r.Method, filepath.Base(r.URL.Path)))
				}
			}
			return err
		}
		return h(w, r)
	})
}

func (a *App) routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", a.wrap(func(w http.ResponseWriter, r *http.Request) error {
		if err := a.store.db.Ping(r.Context()); err != nil {
			return &apiError{503, "database unavailable"}
		}
		writeJSON(w, 200, map[string]string{"status": "ok"})
		return nil
	}))
	m.HandleFunc("GET /api/signup", a.wrap(a.signupInfo))
	m.HandleFunc("POST /api/signup", a.wrap(a.signup))
	m.HandleFunc("POST /api/login", a.wrap(a.login))
	m.HandleFunc("POST /api/forgot", a.wrap(a.forgot))
	m.HandleFunc("POST /api/reset", a.wrap(a.reset))
	m.HandleFunc("POST /api/logout", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1, HttpOnly: true})
		w.WriteHeader(204)
	})
	m.HandleFunc("GET /api/me", a.auth("", func(w http.ResponseWriter, r *http.Request) error {
		writeJSON(w, 200, map[string]any{"user": actorOf(r.Context()), "claude_ready": a.writer.ready, "email_ready": a.mailer.ready()})
		return nil
	}))
	m.HandleFunc("GET /api/proposals", a.auth("", a.list))
	m.HandleFunc("GET /api/proposals/{id}", a.auth("", a.show))
	m.HandleFunc("GET /api/proposals/{id}/pdf", a.auth("", a.pdf))
	m.HandleFunc("GET /api/proposals/{id}/sections/{key}/revisions", a.auth("", a.revisions))
	m.HandleFunc("GET /api/log", a.auth("", a.log))
	m.HandleFunc("GET /api/log.csv", a.auth("", a.logCSV))

	m.HandleFunc("POST /api/proposals", a.auth(roleSales, a.create))
	m.HandleFunc("PUT /api/proposals/{id}/intake", a.auth(roleSales, a.updateIntake))
	m.HandleFunc("POST /api/proposals/{id}/materials", a.auth(roleSales, a.addMaterials))
	m.HandleFunc("DELETE /api/proposals/{id}/materials/{mid}", a.auth(roleSales, a.removeMaterial))
	m.HandleFunc("POST /api/proposals/{id}/generate", a.auth(roleSales, a.generate))
	m.HandleFunc("POST /api/proposals/{id}/by-hand", a.auth(roleSales, a.byHand))
	m.HandleFunc("PUT /api/proposals/{id}/client-email", a.auth(roleSales, a.clientEmail))
	m.HandleFunc("PUT /api/proposals/{id}/sections/{key}", a.auth(roleSales, a.editSection))
	m.HandleFunc("POST /api/proposals/{id}/sections/{key}/regenerate", a.auth(roleSales, a.regenerate))
	m.HandleFunc("POST /api/proposals/{id}/submit", a.auth(roleSales, a.submit))
	m.HandleFunc("POST /api/proposals/{id}/reopen", a.auth(roleSales, a.reopen))
	m.HandleFunc("POST /api/proposals/{id}/send", a.auth(roleSales, a.send))
	m.HandleFunc("POST /api/proposals/{id}/mark-delivered", a.auth(roleSales, a.markDelivered))
	m.HandleFunc("POST /api/proposals/{id}/duplicate", a.auth(roleSales, a.duplicate))
	m.HandleFunc("POST /api/proposals/{id}/archive", a.auth(roleSales, a.archive))
	m.HandleFunc("POST /api/proposals/{id}/link", a.auth(roleSales, a.toggleLink))

	m.HandleFunc("POST /api/proposals/{id}/approve", a.auth(roleApprover, a.approve))
	m.HandleFunc("POST /api/proposals/{id}/request-changes", a.auth(roleApprover, a.requestChanges))

	m.HandleFunc("GET /api/public/{token}", a.wrap(a.publicShow))
	m.HandleFunc("GET /api/public/{token}/pdf", a.wrap(a.publicPDF))
	m.HandleFunc("/api/", a.wrap(func(http.ResponseWriter, *http.Request) error { return notFound("Not found.") }))
	m.HandleFunc("/", a.static)

	guarded := http.NewCrossOriginProtection().Handler(m) // other sites cannot act for a signed-in user
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, start := newRequestID(), time.Now()
		h := w.Header()
		h.Set("X-Request-Id", id)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'self'; base-uri 'none'; form-action 'self'")
		if strings.HasPrefix(a.cfg.BaseURL, "https://") {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		if strings.HasPrefix(r.URL.Path, "/p/") {
			h.Set("X-Robots-Tag", "noindex")
		}
		r.Body = http.MaxBytesReader(w, r.Body, 26<<20)
		sw := &statusWriter{ResponseWriter: w}
		guarded.ServeHTTP(sw, r.WithContext(context.WithValue(r.Context(), keyRequest, id)))
		if strings.HasPrefix(r.URL.Path, "/api/") {
			slog.Info("request", "method", r.Method, "path", safePath(r), "status", max(sw.code, 200), "ms", time.Since(start).Milliseconds(), "request_id", id)
		}
	})
}

func (a *App) static(w http.ResponseWriter, r *http.Request) {
	root := http.Dir(a.cfg.StaticDir)
	if f, err := root.Open(r.URL.Path); err == nil {
		st, serr := f.Stat()
		f.Close()
		if serr == nil && !st.IsDir() {
			if strings.HasPrefix(r.URL.Path, "/assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			http.FileServer(root).ServeHTTP(w, r)
			return
		}
	}
	b, err := os.ReadFile(filepath.Join(a.cfg.StaticDir, "index.html"))
	if err != nil {
		http.Error(w, "The frontend has not been built. Run npm run build in frontend/.", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(b)
}

func decode(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return badRequest("The request could not be read.")
	}
	return nil
}

// view is the full state the workspace needs. Every change returns it.
func (a *App) view(w http.ResponseWriter, r *http.Request, id string) error {
	ctx := context.WithoutCancel(r.Context())
	p, err := a.store.Get(ctx, id)
	if err != nil {
		return err
	}
	events, err := a.store.Events(ctx, p.ID, 100, false)
	if err != nil {
		return err
	}
	blank := []map[string]string{}
	for _, f := range p.Intake.blankFields() {
		blank = append(blank, map[string]string{"key": f.Key, "label": f.Label})
	}
	if msg := p.interrupted(); msg != "" {
		p.LastError = msg
	}
	hasPDF := false
	for _, m := range p.Materials {
		hasPDF = hasPDF || (m.Kind == "pdf" && m.Text == "")
	}
	link := a.link(p)
	out := struct {
		*Proposal
		Generating   bool                `json:"generating"`
		Sending      bool                `json:"sending"`
		Blank        []map[string]string `json:"blank_fields"`
		Blockers     []string            `json:"blockers"`
		Figures      []figureWarning     `json:"unsupported_figures"`
		HasPDF       bool                `json:"has_unsearched_pdf"`
		Events       []Event             `json:"events"`
		ClientLink   string              `json:"client_link,omitempty"`
		EmailPreview map[string]string   `json:"email_preview,omitempty"`
	}{Proposal: p, Generating: p.generating(), Sending: p.sending(), Blank: blank, Blockers: blockers(p),
		Figures: unsupportedFigures(p), HasPDF: hasPDF, Events: events}
	if p.Status == statusApproved || p.Status == statusSent {
		e := buildEmail(p, link)
		out.ClientLink = link
		out.EmailPreview = map[string]string{"to": e.To, "subject": e.Subject, "text": e.Text}
	}
	writeJSON(w, 200, out)
	return nil
}

func (a *App) link(p *Proposal) string { return a.cfg.BaseURL + "/p/" + p.ShareToken }

func (a *App) list(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	tab := q.Get("tab")
	if tab == "" {
		tab = "open"
	}
	if listWhere[tab] == "" {
		return badRequest("There is no such list.")
	}
	if len(q.Get("q")) > 200 {
		return badRequest("Keep the search under 200 characters.")
	}
	limit := pageSize(r)
	ps, err := a.store.List(r.Context(), tab, q.Get("q"), limit+1)
	if err != nil {
		return err
	}
	counts, err := a.store.Counts(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"items": ps[:min(len(ps), limit)], "more": len(ps) > limit, "counts": counts})
	return nil
}

// pageSize reads ?limit=, which grows as the user asks for more.
func pageSize(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || n < 1 {
		return 50
	}
	return min(n, 1000)
}

func (a *App) show(w http.ResponseWriter, r *http.Request) error {
	return a.view(w, r, r.PathValue("id"))
}

func readUploads(r *http.Request) ([]Material, error) {
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			return nil, err
		}
		return nil, badRequest("The upload could not be read.")
	}
	defer r.MultipartForm.RemoveAll()
	var out []Material
	if notes := strings.TrimSpace(r.FormValue("notes")); notes != "" {
		m, err := readMaterial("Pasted notes.txt", []byte(notes))
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	for _, fh := range r.MultipartForm.File["files"] {
		f, err := fh.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(f, maxFile+1))
		f.Close()
		if err != nil {
			return nil, err
		}
		m, err := readMaterial(fh.Filename, data)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, checkTotal(out)
}

func (a *App) create(w http.ResponseWriter, r *http.Request) error {
	mats, err := readUploads(r)
	if err != nil {
		return err
	}
	var in Intake
	if err := json.Unmarshal([]byte(r.FormValue("intake")), &in); err != nil {
		return badRequest("The intake could not be read.")
	}
	in.normalize()
	if err := in.validate(); err != nil {
		return err
	}
	id, err := a.store.Create(r.Context(), actorOf(r.Context()), in, mats, in.CompanyName)
	if err != nil {
		return err
	}
	return a.view(w, r, id)
}

// change runs a mutation and answers with the new state.
func (a *App) change(w http.ResponseWriter, r *http.Request, version int, fn func(pgx.Tx, *Proposal) (entry, error)) error {
	id := r.PathValue("id")
	if err := a.store.Mutate(r.Context(), actorOf(r.Context()), id, version, fn); err != nil {
		return err
	}
	return a.view(w, r, id)
}

func (a *App) updateIntake(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Version int
		Intake  Intake
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	in.Intake.normalize()
	if err := in.Intake.validate(); err != nil {
		return err
	}
	return a.change(w, r, in.Version, func(_ pgx.Tx, p *Proposal) (entry, error) {
		if err := p.requireEditable(); err != nil {
			return entry{}, err
		}
		var changed []string
		for _, f := range intakeFields {
			if *f.Value(&p.Intake) != *f.Value(&in.Intake) {
				changed = append(changed, f.Label)
				p.markOutdated(f)
			}
		}
		p.Intake = in.Intake
		if len(changed) == 0 {
			return entry{}, nil
		}
		return entry{"intake_updated", strings.Join(changed, ", ")}, nil
	})
}

func (a *App) addMaterials(w http.ResponseWriter, r *http.Request) error {
	mats, err := readUploads(r)
	if err != nil {
		return err
	}
	if len(mats) == 0 {
		return badRequest("Choose a file or paste some notes.")
	}
	return a.change(w, r, 0, func(tx pgx.Tx, p *Proposal) (entry, error) {
		if err := p.requireEditable(); err != nil {
			return entry{}, err
		}
		if err := checkTotal(p.Materials, mats); err != nil {
			return entry{}, err
		}
		var names []string
		for _, m := range mats {
			if err := insertMaterial(r.Context(), tx, p.ID, m); err != nil {
				return entry{}, err
			}
			names = append(names, m.Name)
		}
		return entry{"material_added", strings.Join(names, ", ")}, nil
	})
}

func (a *App) removeMaterial(w http.ResponseWriter, r *http.Request) error {
	return a.change(w, r, 0, func(tx pgx.Tx, p *Proposal) (entry, error) {
		if err := p.requireEditable(); err != nil {
			return entry{}, err
		}
		for _, m := range p.Materials {
			if m.ID == r.PathValue("mid") {
				_, err := tx.Exec(r.Context(), `DELETE FROM materials WHERE id=$1`, m.ID)
				return entry{"material_removed", m.Name}, err
			}
		}
		return entry{}, notFound("That material is already gone.")
	})
}

// withClaude claims the proposal, runs a Claude call outside any transaction,
// and saves the result or the failure. It keeps going if the browser goes away.
func (a *App) withClaude(w http.ResponseWriter, r *http.Request, version int, failType string,
	check func(*Proposal) error, work func(context.Context, *Proposal, *Usage) (func(pgx.Tx, *Proposal) (entry, error), error)) error {
	id, who := r.PathValue("id"), actorOf(r.Context())
	var snap *Proposal
	var call int64
	if err := a.store.Mutate(r.Context(), who, id, version, func(tx pgx.Tx, p *Proposal) (entry, error) {
		if err := p.requireEditable(); err != nil {
			return entry{}, err
		}
		if err := check(p); err != nil {
			return entry{}, err
		}
		if err := loadFiles(r.Context(), tx, p); err != nil {
			return entry{}, err
		}
		var err error
		if call, err = reserveClaude(r.Context(), tx, a.cfg, p.ID, failType, who.Name); err != nil {
			return entry{}, err
		}
		now := time.Now()
		p.GeneratingAt = &now
		snap = p
		return entry{}, nil
	}); err != nil {
		return err
	}
	ctx := context.WithoutCancel(r.Context())
	callCtx, cancel := context.WithTimeout(ctx, generateWindow-time.Minute)
	defer cancel()
	var used Usage
	apply, err := work(callCtx, snap, &used)
	if uerr := a.store.FinishClaude(ctx, call, used); uerr != nil {
		slog.Error("could not record Claude usage", "proposal", id, "cost_usd", used.Cost, "error", uerr) // the cautious estimate stays
	}
	day, month, _ := a.store.ClaudeUsage(ctx)
	slog.Info("claude", "last_24h_usd", day, "last_30d_usd", month, "proposal", id, "kind", failType, "model", used.Model, "input_tokens", used.In, "output_tokens", used.Out, "cost_usd", used.Cost)
	if err == nil {
		err = a.store.Mutate(ctx, who, id, 0, func(tx pgx.Tx, p *Proposal) (entry, error) {
			p.GeneratingAt, p.LastError = nil, ""
			return apply(tx, p)
		})
		if err == nil {
			return a.view(w, r, id)
		}
		err = fmt.Errorf("Claude finished, but the result could not be saved: %w", err)
	}
	if cerr := a.store.Mutate(ctx, who, id, 0, func(_ pgx.Tx, p *Proposal) (entry, error) {
		p.GeneratingAt, p.LastError = nil, err.Error()
		return entry{}, nil
	}); cerr != nil {
		slog.Error("could not release generation claim", "proposal", id, "error", cerr)
	}
	a.store.Fail(ctx, who, id, failType, err)
	return upstream(err)
}

func (a *App) generate(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Version int }
	if err := decode(r, &in); err != nil {
		return err
	}
	return a.withClaude(w, r, in.Version, "generated", func(p *Proposal) error { return p.Intake.validate() },
		func(ctx context.Context, snap *Proposal, u *Usage) (func(pgx.Tx, *Proposal) (entry, error), error) {
			res, err := a.writer.Draft(ctx, snap, u)
			if err != nil {
				return nil, err
			}
			enforceBlankFields(snap, res.Sections)
			return func(tx pgx.Tx, p *Proposal) (entry, error) {
				for _, d := range sectionDefs {
					if err := saveSection(ctx, tx, p, d.Key, res.Sections[d.Key], "ai", "Claude"); err != nil {
						return entry{}, err
					}
				}
				p.Gaps, p.MaterialUsed, p.Model = res.Gaps, res.MaterialUsed, res.Model
				return entry{"generated", fmt.Sprintf("%s, open questions: %d", res.Model, len(res.Gaps))}, nil
			}, nil
		})
}

func dropGaps(gaps []Gap, key string) []Gap {
	out := []Gap{}
	for _, g := range gaps {
		if g.Section != key {
			out = append(out, g)
		}
	}
	return out
}

func (a *App) regenerate(w http.ResponseWriter, r *http.Request) error {
	key := r.PathValue("key")
	title, ok := sectionTitle(key)
	if !ok {
		return notFound("There is no such section.")
	}
	var in struct {
		Version     int
		Instruction string
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	in.Instruction = strings.TrimSpace(in.Instruction)
	if len(in.Instruction) > 2000 {
		return badRequest("Keep the instruction under 2,000 characters.")
	}
	return a.withClaude(w, r, in.Version, "section_regenerated", func(p *Proposal) error {
		if p.section(key) == nil {
			return conflict("Generate the full proposal first.")
		}
		return nil
	}, func(ctx context.Context, snap *Proposal, u *Usage) (func(pgx.Tx, *Proposal) (entry, error), error) {
		content, gaps, err := a.writer.Section(ctx, snap, key, in.Instruction, u)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", title, err)
		}
		if in.Instruction == "" {
			m := map[string]string{key: content}
			enforceBlankFields(snap, m)
			content = m[key]
		}
		return func(tx pgx.Tx, p *Proposal) (entry, error) {
			p.Gaps = append(dropGaps(p.Gaps, key), gaps...)
			detail := title
			if in.Instruction != "" {
				detail += ": " + in.Instruction
			}
			return entry{"section_regenerated", detail}, saveSection(ctx, tx, p, key, content, "ai", "Claude")
		}, nil
	})
}

func (a *App) editSection(w http.ResponseWriter, r *http.Request) error {
	key := r.PathValue("key")
	title, ok := sectionTitle(key)
	if !ok {
		return notFound("There is no such section.")
	}
	var in struct {
		Version int
		Content string
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	in.Content = strings.TrimSpace(strings.ReplaceAll(in.Content, "\r\n", "\n"))
	if in.Content == "" {
		return badRequest("A section cannot be empty.")
	}
	if len(in.Content) > 30000 {
		return badRequest("This section is too long.")
	}
	return a.change(w, r, in.Version, func(tx pgx.Tx, p *Proposal) (entry, error) {
		if err := p.requireEditable(); err != nil {
			return entry{}, err
		}
		if p.section(key) == nil {
			return entry{}, conflict("Generate the full proposal first.")
		}
		p.Gaps = dropGaps(p.Gaps, key) // a person has now dealt with this section
		return entry{"section_edited", title}, saveSection(r.Context(), tx, p, key, in.Content, "edited", actorOf(r.Context()).Name)
	})
}

func (a *App) revisions(w http.ResponseWriter, r *http.Request) error {
	p, err := a.store.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	revs, err := a.store.Revisions(r.Context(), p.ID, r.PathValue("key"))
	if err != nil {
		return err
	}
	writeJSON(w, 200, revs)
	return nil
}

func (a *App) submit(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Version int }
	if err := decode(r, &in); err != nil {
		return err
	}
	return a.change(w, r, in.Version, func(_ pgx.Tx, p *Proposal) (entry, error) {
		if err := p.requireEditable(); err != nil {
			return entry{}, err
		}
		if b := blockers(p); len(b) > 0 {
			return entry{}, conflict("Not ready for approval. %s", strings.Join(b, " "))
		}
		who := actorOf(r.Context())
		p.Status, p.SubmittedBy, p.SubmittedByID, p.ReviewNote = statusInReview, who.Name, who.ID, ""
		return entry{"submitted", ""}, nil
	})
}

func (a *App) approve(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Version int
		Note    string
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Version == 0 {
		return badRequest("The approval must name the version that was reviewed.")
	}
	id, who := r.PathValue("id"), actorOf(r.Context())
	err := a.store.Mutate(r.Context(), who, id, in.Version, func(tx pgx.Tx, p *Proposal) (entry, error) {
		if p.Status != statusInReview {
			return entry{}, conflict("This proposal is not waiting for approval.")
		}
		if who.ID == p.SubmittedByID || (p.SubmittedByID == "" && samePerson(who.Name, p.SubmittedBy)) {
			return entry{}, forbidden("%s submitted this proposal, so someone else has to approve it.", p.SubmittedBy)
		}
		if b := blockers(p); len(b) > 0 {
			return entry{}, conflict("Not ready for approval. %s", strings.Join(b, " "))
		}
		// The document is built first: if it fails, the proposal stays unapproved.
		pdf, err := a.render(p, false)
		if err != nil {
			return entry{}, upstream(fmt.Errorf("The PDF could not be created, so the proposal was not approved: %w", err))
		}
		hash, err := saveDocument(r.Context(), tx, p, pdf, who.Name)
		if err != nil {
			return entry{}, fmt.Errorf("saving the approved PDF: %w", err)
		}
		now := time.Now()
		p.Status, p.ApprovedBy, p.ApprovedAt, p.ReviewNote, p.LastError = statusApproved, who.Name, &now, strings.TrimSpace(in.Note), ""
		return entry{"approved", "PDF " + hash[:12]}, nil
	})
	if err != nil {
		var ae *apiError
		if !errors.As(err, &ae) || ae.status >= 500 {
			a.store.Fail(r.Context(), who, id, "approved", err)
		}
		return err
	}
	return a.view(w, r, id)
}

func samePerson(a, b string) bool {
	return strings.EqualFold(strings.Join(strings.Fields(a), " "), strings.Join(strings.Fields(b), " "))
}

// duplicate starts a new draft from an existing proposal, for a follow-up or a
// revision after delivery. It never copies an approval.
func (a *App) duplicate(w http.ResponseWriter, r *http.Request) error {
	p, err := a.store.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if err := loadFiles(r.Context(), a.store.db, p); err != nil {
		return err
	}
	who := actorOf(r.Context())
	id, err := a.store.Create(r.Context(), who, p.Intake, p.Materials, "Copied from "+p.Ref)
	if err != nil {
		return err
	}
	if len(p.Sections) > 0 {
		if err := a.store.Mutate(r.Context(), who, id, 0, func(tx pgx.Tx, n *Proposal) (entry, error) {
			for _, s := range p.Sections {
				if err := saveSection(r.Context(), tx, n, s.Key, s.Content, s.Source, s.UpdatedBy); err != nil {
					return entry{}, err
				}
			}
			n.Gaps, n.MaterialUsed, n.Model, n.Outdated = p.Gaps, p.MaterialUsed, p.Model, p.Outdated
			return entry{}, nil
		}); err != nil {
			return err
		}
	}
	return a.view(w, r, id)
}

func (a *App) archive(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Version  int
		Archived bool
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	return a.change(w, r, in.Version, func(_ pgx.Tx, p *Proposal) (entry, error) {
		if p.generating() || p.sending() {
			return entry{}, conflict("Wait for the current step to finish.")
		}
		if p.Archived == in.Archived {
			return entry{}, conflict("That is already done.")
		}
		p.Archived = in.Archived
		if in.Archived {
			return entry{"archived", "The client link is off while archived"}, nil
		}
		return entry{"restored", ""}, nil
	})
}

// toggleLink lets a salesperson cut off access, for example after sending to the wrong person.
func (a *App) toggleLink(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Version  int
		Disabled bool
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	return a.change(w, r, in.Version, func(_ pgx.Tx, p *Proposal) (entry, error) {
		if p.Status != statusApproved && p.Status != statusSent {
			return entry{}, conflict("There is no client link yet.")
		}
		if p.LinkDisabled == in.Disabled {
			return entry{}, conflict("That is already done.")
		}
		p.LinkDisabled = in.Disabled
		if in.Disabled {
			return entry{"link_disabled", ""}, nil
		}
		return entry{"link_enabled", ""}, nil
	})
}

func (a *App) requestChanges(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Version int
		Note    string
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	in.Note = strings.TrimSpace(in.Note)
	if in.Note == "" || len(in.Note) > 4000 {
		return badRequest("Say what needs to change.")
	}
	return a.change(w, r, in.Version, func(_ pgx.Tx, p *Proposal) (entry, error) {
		if p.Status != statusInReview {
			return entry{}, conflict("This proposal is not waiting for approval.")
		}
		p.Status, p.ReviewNote = statusChanges, in.Note
		return entry{"changes_requested", in.Note}, nil
	})
}

func (a *App) reopen(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Version int }
	if err := decode(r, &in); err != nil {
		return err
	}
	return a.change(w, r, in.Version, func(_ pgx.Tx, p *Proposal) (entry, error) {
		if p.Status != statusInReview && p.Status != statusApproved {
			return entry{}, conflict("Only a proposal that is in review or approved can be reopened.")
		}
		if p.sending() {
			return entry{}, conflict("This proposal is being sent right now.")
		}
		p.Status, p.ApprovedBy, p.ApprovedAt, p.SubmittedBy, p.SubmittedByID, p.LastError = statusDraft, "", nil, "", "", ""
		return entry{"reopened", "Approval withdrawn"}, nil
	})
}

// publicAddress refuses to email links that only work on the server itself.
func (a *App) publicAddress(r *http.Request) error {
	if u, err := url.Parse(a.cfg.BaseURL); err != nil || (isLocal(u.Host) && !isLocal(r.Host)) {
		return conflict("The app does not know its public address, so nobody could open the link. Set APP_BASE_URL on the server first.")
	}
	return nil
}

// clientEmail changes only where the proposal goes. The approved document does
// not contain the address, so the approval stands. The change is logged.
func (a *App) clientEmail(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Version int
		Email   string
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	in.Email = strings.TrimSpace(in.Email)
	if !validEmail(in.Email) {
		return badRequest("Enter a valid email address for the client.")
	}
	return a.change(w, r, in.Version, func(_ pgx.Tx, p *Proposal) (entry, error) {
		if p.Status == statusSent {
			return entry{}, conflict("This proposal has already been delivered. Make a copy to send it to someone else.")
		}
		if p.sending() || p.generating() {
			return entry{}, conflict("Wait for the current step to finish.")
		}
		old := p.Intake.ClientEmail
		if old == in.Email {
			return entry{}, nil
		}
		if old == "" {
			old = "none"
		}
		p.Intake.ClientEmail = in.Email
		return entry{"client_email_changed", old + " to " + in.Email}, nil
	})
}

// byHand starts a draft from the company template, so work can go on when
// Claude is unavailable or out of credit.
func (a *App) byHand(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Version int }
	if err := decode(r, &in); err != nil {
		return err
	}
	return a.change(w, r, in.Version, func(tx pgx.Tx, p *Proposal) (entry, error) {
		if err := p.requireEditable(); err != nil {
			return entry{}, err
		}
		if len(p.Sections) > 0 {
			return entry{}, conflict("This proposal already has a draft.")
		}
		who := actorOf(r.Context()).Name
		for key, text := range templateSections(p.Intake) {
			if err := saveSection(r.Context(), tx, p, key, text, "edited", who); err != nil {
				return entry{}, err
			}
		}
		p.LastError = ""
		return entry{"started_by_hand", ""}, nil
	})
}

func (a *App) send(w http.ResponseWriter, r *http.Request) error {
	var in struct{ Version int }
	if err := decode(r, &in); err != nil {
		return err
	}
	if err := a.publicAddress(r); err != nil {
		return err
	}
	id, who := r.PathValue("id"), actorOf(r.Context())
	var snap *Proposal
	if err := a.store.Mutate(r.Context(), who, id, in.Version, func(tx pgx.Tx, p *Proposal) (entry, error) {
		if p.Status == statusSent {
			return entry{}, conflict("This proposal has already been delivered.")
		}
		if p.Status != statusApproved {
			return entry{}, conflict("This proposal cannot be sent before it is approved.")
		}
		if p.LinkDisabled {
			return entry{}, conflict("The client link is turned off. Turn it on before you send the email.")
		}
		var sent int
		if err := tx.QueryRow(r.Context(), `SELECT count(*) FROM events WHERE type='sent' AND outcome='ok' AND detail LIKE 'Email to %' AND created_at > now() - interval '24 hours'`).Scan(&sent); err != nil {
			return entry{}, err
		}
		if sent >= a.cfg.DailyEmailLimit {
			return entry{}, conflict("The app has reached its limit of %d emails in 24 hours. Share the link yourself, or try again later.", a.cfg.DailyEmailLimit)
		}
		if p.sending() {
			return entry{}, conflict("This proposal is already being sent.")
		}
		now := time.Now()
		p.SendingAt = &now // claimed, so a double click cannot send twice
		snap = p
		return entry{}, nil
	}); err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.status == 409 {
			a.store.Fail(r.Context(), who, id, "sent", err)
		}
		return err
	}
	ctx := context.WithoutCancel(r.Context())
	link := a.link(snap)
	mail := buildEmail(snap, link)
	var ref string
	var err error
	if mail.Filename, mail.PDF, err = a.store.ApprovedPDF(ctx, id); err == nil {
		ref, err = a.mailer.Send(ctx, mail, link)
	}
	if err != nil {
		if cerr := a.store.Mutate(ctx, who, id, 0, func(_ pgx.Tx, p *Proposal) (entry, error) {
			p.SendingAt, p.LastError = nil, err.Error()
			return entry{}, nil
		}); cerr != nil {
			slog.Error("could not release send claim", "proposal", id, "error", cerr)
		}
		a.store.Fail(ctx, who, id, "sent", err)
		return upstream(err)
	}
	// The email is out, so try hard to record it.
	for i := 0; i < 3; i++ {
		if err = a.store.Mutate(ctx, who, id, 0, func(_ pgx.Tx, p *Proposal) (entry, error) {
			now := time.Now()
			p.Status, p.DeliveredAt, p.DeliveredVia, p.DeliveryRef = statusSent, &now, "email", ref
			p.SendingAt, p.LastError = nil, ""
			return entry{"sent", "Email to " + mail.To + " " + ref}, nil
		}); err == nil {
			return a.view(w, r, id)
		}
		time.Sleep(time.Second)
	}
	slog.Error("email sent but not logged", "proposal", id, "message_id", ref, "error", err, "request_id", requestID(ctx))
	return &apiError{500, "The email was sent to " + mail.To + " (message " + ref + "), but logging it failed. Do not send it again. Use “Mark as delivered” to fix the record."}
}

func (a *App) markDelivered(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Version int
		Note    string
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	in.Note = strings.TrimSpace(in.Note)
	if in.Note == "" || len(in.Note) > 500 {
		return badRequest("Say how the client received it, for example “Shared the link on WhatsApp”.")
	}
	return a.change(w, r, in.Version, func(_ pgx.Tx, p *Proposal) (entry, error) {
		if p.Status != statusApproved {
			return entry{}, conflict("Only an approved proposal can be marked as delivered.")
		}
		now := time.Now()
		p.Status, p.DeliveredAt, p.DeliveredVia, p.DeliveryRef = statusSent, &now, "manual", in.Note
		p.SendingAt, p.LastError = nil, ""
		return entry{"sent", "Delivered by hand: " + in.Note}, nil
	})
}

func servePDF(w http.ResponseWriter, r *http.Request, name string, b []byte) {
	disp := "inline"
	if r.URL.Query().Has("download") {
		disp = "attachment"
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": name}))
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.Write(b)
}

func (a *App) pdf(w http.ResponseWriter, r *http.Request) error {
	p, err := a.store.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if p.Status == statusApproved || p.Status == statusSent {
		name, b, err := a.store.ApprovedPDF(r.Context(), p.ID)
		if err != nil {
			return err
		}
		servePDF(w, r, name, b)
		return nil
	}
	if len(p.Sections) == 0 {
		return conflict("Generate the proposal first.")
	}
	b, err := a.render(p, true)
	if err != nil {
		a.store.Fail(r.Context(), actorOf(r.Context()), p.ID, "pdf_preview", err)
		return upstream(fmt.Errorf("The PDF could not be created: %w", err))
	}
	servePDF(w, r, "DRAFT-"+pdfName(p), b)
	return nil
}

func (a *App) publicShow(w http.ResponseWriter, r *http.Request) error {
	p, err := a.store.GetShared(r.Context(), r.PathValue("token"))
	if err != nil {
		return err
	}
	type sec struct {
		Key     string `json:"key"`
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	secs := []sec{}
	for _, s := range p.Sections {
		secs = append(secs, sec{s.Key, s.Title, s.Content})
	}
	// Only what the client should see: no internal notes, names or log entries.
	writeJSON(w, 200, map[string]any{"ref": p.Ref, "client_name": p.Intake.ClientName, "company_name": p.Intake.CompanyName,
		"salesperson_name": p.Intake.SalespersonName, "date_of_call": p.Intake.DateOfCall, "sections": secs})
	return nil
}

func (a *App) publicPDF(w http.ResponseWriter, r *http.Request) error {
	p, err := a.store.GetShared(r.Context(), r.PathValue("token"))
	if err != nil {
		return err
	}
	name, b, err := a.store.ApprovedPDF(r.Context(), p.ID)
	if err != nil {
		return err
	}
	servePDF(w, r, name, b)
	return nil
}

func (a *App) log(w http.ResponseWriter, r *http.Request) error {
	limit := pageSize(r)
	ev, err := a.store.Events(r.Context(), "", limit+1, r.URL.Query().Has("failed"))
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"items": ev[:min(len(ev), limit)], "more": len(ev) > limit})
	return nil
}

// csvSafe stops a spreadsheet from running a cell as a formula.
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func (a *App) logCSV(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="koya-proposal-log.csv"`)
	cw := csv.NewWriter(w)
	cw.Write([]string{"Reference", "Client", "Company", "Client email", "Salesperson", "Date of call", "Pricing", "Status", "Created", "Approved by", "Approved at", "Delivered at", "Delivered via", "Delivery reference", "Last error"})
	ts := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	err := a.store.Each(r.Context(), func(p *Proposal) error {
		row := []string{p.Ref, p.Intake.ClientName, p.Intake.CompanyName, p.Intake.ClientEmail, p.Intake.SalespersonName, p.Intake.DateOfCall,
			p.Intake.EstimatedPricing, p.Status, ts(&p.CreatedAt), p.ApprovedBy, ts(p.ApprovedAt), ts(p.DeliveredAt), p.DeliveredVia, p.DeliveryRef, p.LastError}
		for i := range row {
			row[i] = csvSafe(row[i])
		}
		return cw.Write(row)
	})
	if err != nil {
		// Part of the file is already out, so break the download instead of passing it off as complete.
		slog.Error("CSV export failed", "error", err, "request_id", requestID(r.Context()))
		panic(http.ErrAbortHandler)
	}
	cw.Flush()
	return nil
}
