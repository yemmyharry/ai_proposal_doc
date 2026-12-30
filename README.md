# Koya Proposals

A web app that turns discovery-call notes into a client proposal. Claude writes the draft, a salesperson revises it, an approver signs it off, and only then can it reach the client.

- `backend/`: Go API, Postgres, Claude, PDF and email
- `frontend/`: React app

## Run it

You need Go 1.26, Node 22 and Postgres.

```bash
createdb -T template0 koya_proposals
cp .env.example .env    # then fill it in
cd frontend && npm install && npm run build && cd ..
cd backend && set -a && source ../.env && set +a && go run .
```

Open http://localhost:8080 and create an account. Nobody can approve their own proposal, so create a second account with the other role to try the whole flow.

Claude needs `ANTHROPIC_API_KEY`, and email needs `BREVO_API_KEY` and `EMAIL_FROM`. The app starts without them. `.env.example` explains every setting.

## Test it

```bash
createdb -T template0 koya_proposals_test
cd backend && TEST_DATABASE_URL="postgres://localhost/koya_proposals_test?sslmode=disable" go test ./...
```

The tests use stand-ins for Claude and Brevo, so they cost nothing and send nothing.
