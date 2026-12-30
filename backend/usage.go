package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/jackc/pgx/v5"
)

const (
	maxClaudeParallel = 8    // across all server instances
	reservedCost      = 0.10 // assumed for a request until its real usage is known
)

// prices are US dollars per million tokens, input then output. The most specific
// prefix comes first. Check them against https://claude.com/pricing when the model changes.
var prices = []struct {
	prefix  string
	in, out float64
}{
	{"claude-opus-5-6", 4, 20}, {"claude-opus-5-5", 4, 20}, {"claude-opus-", 5, 25},
	{"claude-sonnet-5", 2, 10}, {"claude-sonnet-", 3, 15},
	{"claude-fable-5-2", 8, 40},
}

// Usage adds up what one action cost, including attempts that were thrown away.
type Usage struct {
	Model   string
	In, Out int64
	Cost    float64
	Unknown bool // a request got no answer, so it may still have been billed
}

func (u *Usage) add(model string, m anthropic.BetaUsage) {
	in, out := 10.0, 50.0 // an unknown model is assumed to be expensive
	for _, p := range prices {
		if strings.HasPrefix(model, p.prefix) {
			in, out = p.in, p.out
			break
		}
	}
	tokens := m.InputTokens + m.CacheCreationInputTokens + m.CacheReadInputTokens
	u.Model = model
	u.In += tokens
	u.Out += m.OutputTokens
	u.Cost += (float64(tokens)*in + float64(m.OutputTokens)*out) / 1e6
}

// reserveClaude runs inside the transaction that claims the proposal. The lock
// makes "check the limits, then record the call" one step for all instances.
func reserveClaude(ctx context.Context, tx pgx.Tx, cfg Config, proposal, kind, actor string) (id int64, err error) {
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7311002)`); err != nil {
		return
	}
	var calls, running int
	var spent float64
	if err = tx.QueryRow(ctx, `SELECT count(*), coalesce(sum(cost_usd),0),
		count(*) FILTER (WHERE finished_at IS NULL AND created_at > now() - $1::interval)
		FROM claude_calls WHERE created_at > now() - interval '24 hours'`, fmt.Sprintf("%d seconds", int(generateWindow.Seconds()))).Scan(&calls, &spent, &running); err != nil {
		return
	}
	switch {
	case calls >= cfg.DailyClaudeLimit:
		return 0, &apiError{429, fmt.Sprintf("The app has reached its limit of %d Claude calls in 24 hours.", cfg.DailyClaudeLimit)}
	case spent >= cfg.DailyClaudeBudget:
		return 0, &apiError{429, fmt.Sprintf("The app has reached its Claude budget of $%.2f in 24 hours. You can still edit sections by hand.", cfg.DailyClaudeBudget)}
	case running >= maxClaudeParallel:
		return 0, &apiError{429, "Claude is busy with other proposals. Try again in a minute."}
	}
	err = tx.QueryRow(ctx, `INSERT INTO claude_calls (proposal_id, kind, actor, cost_usd) VALUES ($1,$2,$3,$4) RETURNING id`,
		proposal, kind, actor, reservedCost).Scan(&id)
	return
}

func (s *Store) FinishClaude(ctx context.Context, id int64, u Usage) error {
	cost := u.Cost
	if u.Unknown {
		cost += reservedCost
	}
	_, err := s.db.Exec(ctx, `UPDATE claude_calls SET model=$2, input_tokens=$3, output_tokens=$4, cost_usd=$5, finished_at=now() WHERE id=$1`,
		id, u.Model, u.In, u.Out, cost)
	return err
}

type usageTotal struct {
	Calls int     `json:"calls"`
	Cost  float64 `json:"cost_usd"`
}

func (s *Store) ClaudeUsage(ctx context.Context) (day, month usageTotal, err error) {
	err = s.db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE created_at > now() - interval '24 hours'),
		coalesce(sum(cost_usd) FILTER (WHERE created_at > now() - interval '24 hours'),0), count(*), coalesce(sum(cost_usd),0)
		FROM claude_calls WHERE created_at > now() - interval '30 days'`).Scan(&day.Calls, &day.Cost, &month.Calls, &month.Cost)
	return
}
