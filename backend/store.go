package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schemaSQL string

type Store struct{ db *pgxpool.Pool }

func openStore(ctx context.Context, url string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(url, "pool_max_conns") {
		cfg.MaxConns = 10 // per instance; small Postgres plans allow about 100 in total
	}
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		_, err := c.Exec(ctx, `SET statement_timeout='30s'; SET lock_timeout='10s'; SET idle_in_transaction_session_timeout='60s'`)
		return err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	// A freshly created database can take a few seconds to accept connections.
	for i := 0; ; i++ {
		if err = pool.Ping(ctx); err == nil {
			break
		}
		if i == 9 {
			return nil, err
		}
		time.Sleep(2 * time.Second)
	}
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// Instances that start together take turns, and a large index may take a while.
		if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout=0; SET LOCAL lock_timeout='60s'; SELECT pg_advisory_xact_lock(7311001)`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, schemaSQL)
		return err
	}); err != nil {
		return nil, err
	}
	return &Store{pool}, nil
}

const proposalCols = `id::text, number, share_token, status, version, intake, gaps, material_used, model,
 created_by, submitted_by, approved_by, approved_at, review_note, delivered_at, delivered_via, delivery_ref,
 last_error, generating_at, sending_at, created_at, updated_at, outdated, archived, link_disabled, submitted_by_id`

func scanProposal(row pgx.Row) (*Proposal, error) {
	var p Proposal
	err := row.Scan(&p.ID, &p.Number, &p.ShareToken, &p.Status, &p.Version, &p.Intake, &p.Gaps, &p.MaterialUsed, &p.Model,
		&p.CreatedBy, &p.SubmittedBy, &p.ApprovedBy, &p.ApprovedAt, &p.ReviewNote, &p.DeliveredAt, &p.DeliveredVia, &p.DeliveryRef,
		&p.LastError, &p.GeneratingAt, &p.SendingAt, &p.CreatedAt, &p.UpdatedAt,
		&p.Outdated, &p.Archived, &p.LinkDisabled, &p.SubmittedByID)
	var pgErr *pgconn.PgError
	if errors.Is(err, pgx.ErrNoRows) || (errors.As(err, &pgErr) && pgErr.Code == "22P02") { // not a uuid
		return nil, notFound("Proposal not found.")
	}
	if err != nil {
		return nil, err
	}
	p.Ref = proposalRef(p.Number)
	return &p, nil
}

type querier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

func loadChildren(ctx context.Context, q querier, p *Proposal) error {
	rows, err := q.Query(ctx, `SELECT key, content, source, updated_by, updated_at FROM sections WHERE proposal_id=$1`, p.ID)
	if err != nil {
		return err
	}
	byKey := map[string]Section{}
	for rows.Next() {
		var s Section
		if err := rows.Scan(&s.Key, &s.Content, &s.Source, &s.UpdatedBy, &s.UpdatedAt); err != nil {
			rows.Close()
			return err
		}
		byKey[s.Key] = s
	}
	if err := rows.Err(); err != nil {
		return err
	}
	p.Sections = []Section{}
	for _, d := range sectionDefs {
		if s, ok := byKey[d.Key]; ok {
			s.Title = d.Title
			p.Sections = append(p.Sections, s)
		}
	}
	rows, err = q.Query(ctx, `SELECT id::text, name, kind, size, text FROM materials WHERE proposal_id=$1 ORDER BY created_at, id`, p.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	p.Materials = []Material{}
	for rows.Next() {
		var m Material
		if err := rows.Scan(&m.ID, &m.Name, &m.Kind, &m.Size, &m.Text); err != nil {
			return err
		}
		p.Materials = append(p.Materials, m)
	}
	return rows.Err()
}

// loadFiles fetches the uploaded files themselves. They can be 15 MB, so only
// the steps that need them (asking Claude, making a copy) load them.
func loadFiles(ctx context.Context, q querier, p *Proposal) error {
	for i := range p.Materials {
		if err := q.QueryRow(ctx, `SELECT data FROM materials WHERE id=$1`, p.Materials[i].ID).Scan(&p.Materials[i].Data); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Get(ctx context.Context, id string) (*Proposal, error) {
	p, err := scanProposal(s.db.QueryRow(ctx, `SELECT `+proposalCols+` FROM proposals WHERE id=$1`, id))
	if err != nil {
		return nil, err
	}
	return p, loadChildren(ctx, s.db, p)
}

// GetShared returns a proposal only while the client is allowed to see it.
func (s *Store) GetShared(ctx context.Context, token string) (*Proposal, error) {
	p, err := scanProposal(s.db.QueryRow(ctx, `SELECT `+proposalCols+` FROM proposals WHERE share_token=$1 AND status IN ('approved','sent') AND NOT archived AND NOT link_disabled`, token))
	if err != nil {
		return nil, err
	}
	return p, loadChildren(ctx, s.db, p)
}

// listWhere maps each tab in the list to its rows.
var listWhere = map[string]string{
	"open":      "NOT archived",
	"writing":   "NOT archived AND status IN ('draft','changes_requested')",
	"in_review": "NOT archived AND status='in_review'",
	"approved":  "NOT archived AND status='approved'",
	"sent":      "NOT archived AND status='sent'",
	"archived":  "archived",
}

// List returns the newest proposals in a tab. Every word must match.
func (s *Store) List(ctx context.Context, tab, search string, limit int) ([]*Proposal, error) {
	where, args := listWhere[tab], []any{limit}
	for _, w := range strings.Fields(strings.ToLower(search)) {
		args = append(args, w)
		where += fmt.Sprintf(" AND strpos(search, $%d) > 0", len(args))
	}
	rows, err := s.db.Query(ctx, `SELECT `+proposalCols+` FROM proposals WHERE `+where+` ORDER BY updated_at DESC, id LIMIT $1`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Proposal{}
	for rows.Next() {
		p, err := scanProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) Counts(ctx context.Context) (map[string]int, error) {
	out, cols := map[string]int{}, []string{}
	tabs := slices.Sorted(maps.Keys(listWhere))
	for _, t := range tabs {
		cols = append(cols, "count(*) FILTER (WHERE "+listWhere[t]+")")
	}
	n := make([]int, len(tabs))
	dest := make([]any, len(tabs))
	for i := range n {
		dest[i] = &n[i]
	}
	if err := s.db.QueryRow(ctx, `SELECT `+strings.Join(cols, ",")+` FROM proposals`).Scan(dest...); err != nil {
		return nil, err
	}
	for i, t := range tabs {
		out[t] = n[i]
	}
	return out, nil
}

// Each visits every proposal without holding them all in memory.
func (s *Store) Each(ctx context.Context, fn func(*Proposal) error) error {
	rows, err := s.db.Query(ctx, `SELECT `+proposalCols+` FROM proposals ORDER BY number DESC`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		p, err := scanProposal(rows)
		if err != nil {
			return err
		}
		if err := fn(p); err != nil {
			return err
		}
	}
	return rows.Err()
}

type entry struct{ Type, Detail string }

func insertEvent(ctx context.Context, tx pgx.Tx, id any, a Actor, typ, outcome, detail string) error {
	_, err := tx.Exec(ctx, `INSERT INTO events (proposal_id, type, outcome, actor, role, detail, request_id) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		id, typ, outcome, a.Name, a.Role, detail, requestID(ctx))
	return err
}

func (s *Store) Create(ctx context.Context, a Actor, in Intake, mats []Material, detail string) (string, error) {
	b := make([]byte, 24)
	rand.Read(b)
	var id string
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO proposals (share_token, intake, created_by) VALUES ($1,$2,$3) RETURNING id::text`,
			hex.EncodeToString(b), in, a.Name).Scan(&id); err != nil {
			return err
		}
		for _, m := range mats {
			if err := insertMaterial(ctx, tx, id, m); err != nil {
				return err
			}
		}
		return insertEvent(ctx, tx, id, a, "created", "ok", detail)
	})
	return id, err
}

func insertMaterial(ctx context.Context, tx pgx.Tx, id string, m Material) error {
	_, err := tx.Exec(ctx, `INSERT INTO materials (proposal_id, name, kind, text, data, size) VALUES ($1,$2,$3,$4,$5,$6)`,
		id, m.Name, m.Kind, m.Text, m.Data, m.Size)
	return err
}

// Mutate is the only way an existing proposal changes. It locks the row, checks
// that the caller saw the current version (0 skips the check), applies fn, and
// writes the log entry in the same transaction: no log entry, no change.
// An archived proposal is frozen; only Archive can bring it back.
func (s *Store) Mutate(ctx context.Context, a Actor, id string, version int, fn func(pgx.Tx, *Proposal) (entry, error)) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		p, err := scanProposal(tx.QueryRow(ctx, `SELECT `+proposalCols+` FROM proposals WHERE id=$1 FOR UPDATE`, id))
		if err != nil {
			return err
		}
		if version != 0 && version != p.Version {
			return conflict("Someone else changed this proposal. You now have the latest version, so check it and try again.")
		}
		archived := p.Archived
		if err := loadChildren(ctx, tx, p); err != nil {
			return err
		}
		e, err := fn(tx, p)
		if err != nil {
			return err
		}
		if archived && p.Archived {
			return conflict("This proposal is archived. Restore it first.")
		}
		if p.Outdated == nil {
			p.Outdated = map[string][]string{}
		}
		if p.Gaps == nil {
			p.Gaps = []Gap{}
		}
		if p.MaterialUsed == nil {
			p.MaterialUsed = []string{}
		}
		if _, err := tx.Exec(ctx, `UPDATE proposals SET status=$2, version=version+1, intake=$3, gaps=$4, material_used=$5, model=$6,
			submitted_by=$7, approved_by=$8, approved_at=$9, review_note=$10, delivered_at=$11, delivered_via=$12, delivery_ref=$13,
			last_error=$14, generating_at=$15, sending_at=$16, outdated=$17, archived=$18, link_disabled=$19, submitted_by_id=$20, updated_at=now() WHERE id=$1`,
			p.ID, p.Status, p.Intake, p.Gaps, p.MaterialUsed, p.Model, p.SubmittedBy, p.ApprovedBy, p.ApprovedAt, p.ReviewNote,
			p.DeliveredAt, p.DeliveredVia, p.DeliveryRef, p.LastError, p.GeneratingAt, p.SendingAt,
			p.Outdated, p.Archived, p.LinkDisabled, p.SubmittedByID); err != nil {
			return err
		}
		if e.Type == "" {
			return nil
		}
		return insertEvent(ctx, tx, p.ID, a, e.Type, "ok", e.Detail)
	})
}

func saveSection(ctx context.Context, tx pgx.Tx, p *Proposal, key, content, source, author string) error {
	if _, err := tx.Exec(ctx, `INSERT INTO sections (proposal_id, key, content, source, updated_by) VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (proposal_id, key) DO UPDATE SET content=$3, source=$4, updated_by=$5, updated_at=now()`,
		p.ID, key, content, source, author); err != nil {
		return err
	}
	delete(p.Outdated, key)
	_, err := tx.Exec(ctx, `INSERT INTO section_revisions (proposal_id, key, content, source, author) VALUES ($1,$2,$3,$4,$5)`,
		p.ID, key, content, source, author)
	return err
}

func (s *Store) Revisions(ctx context.Context, id, key string) ([]Section, error) {
	rows, err := s.db.Query(ctx, `SELECT key, content, source, author, created_at FROM section_revisions
		WHERE proposal_id=$1 AND key=$2 ORDER BY id DESC LIMIT 50`, id, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Section{}
	for rows.Next() {
		var r Section
		if err := rows.Scan(&r.Key, &r.Content, &r.Source, &r.UpdatedBy, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func saveDocument(ctx context.Context, tx pgx.Tx, p *Proposal, pdf []byte, approver string) (string, error) {
	sum := sha256.Sum256(pdf)
	h := hex.EncodeToString(sum[:])
	_, err := tx.Exec(ctx, `INSERT INTO documents (proposal_id, filename, pdf, sha256, approved_by) VALUES ($1,$2,$3,$4,$5)`,
		p.ID, pdfName(p), pdf, h, approver)
	return h, err
}

func (s *Store) ApprovedPDF(ctx context.Context, id string) (name string, pdf []byte, err error) {
	err = s.db.QueryRow(ctx, `SELECT filename, pdf FROM documents WHERE proposal_id=$1 ORDER BY id DESC LIMIT 1`, id).Scan(&name, &pdf)
	if errors.Is(err, pgx.ErrNoRows) {
		err = notFound("No approved document exists yet.")
	}
	return
}

// Fail records a failed action. If the database itself is the problem the
// failure still reaches the server log with the same request id.
func (s *Store) Fail(ctx context.Context, a Actor, id, typ string, cause error) {
	slog.Error("action failed", "type", typ, "proposal", id, "actor", a.Name, "error", cause, "request_id", requestID(ctx))
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		return insertEvent(ctx, tx, id, a, typ, "failed", cause.Error())
	})
	if err != nil {
		slog.Error("could not write failure to the event log", "type", typ, "proposal", id, "error", err, "request_id", requestID(ctx))
	}
}

func (s *Store) Events(ctx context.Context, id string, limit int, failedOnly bool) ([]Event, error) {
	var pid *string
	if id != "" {
		pid = &id
	}
	rows, err := s.db.Query(ctx, `SELECT e.id, e.proposal_id::text, coalesce(p.number,0), coalesce(p.intake->>'company_name',''),
		e.type, e.outcome, e.actor, e.role, e.detail, e.request_id, e.created_at
		FROM events e LEFT JOIN proposals p ON p.id=e.proposal_id
		WHERE ($1::uuid IS NULL OR e.proposal_id=$1) AND (NOT $3 OR e.outcome='failed') ORDER BY e.id DESC LIMIT $2`, pid, limit, failedOnly)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		var n int64
		if err := rows.Scan(&e.ID, &e.ProposalID, &n, &e.Company, &e.Type, &e.Outcome, &e.Actor, &e.Role, &e.Detail, &e.RequestID, &e.CreatedAt); err != nil {
			return nil, err
		}
		if n > 0 {
			e.Ref = proposalRef(n)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
