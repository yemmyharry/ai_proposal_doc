# Koya Proposals

Week 3 project: a web app that turns discovery-call notes into a client proposal. Claude writes the draft, a salesperson revises it, an approver signs it off, and only then can it reach the client. Every action is logged.

- `backend/`: Go API, Postgres access, Claude calls, PDF and email
- `frontend/`: React app

## Run it locally

You need Go 1.26, Node 22 and Postgres.

```bash
createdb -T template0 koya_proposals
cp .env.example .env    # then fill it in
cd frontend && npm install && npm run build && cd ..
cd backend && set -a && source ../.env && set +a && go run .
```

Open http://localhost:8080. For frontend work, also run `npm run dev` in `frontend/`.

## Test it

```bash
createdb -T template0 koya_proposals_test
cd backend && TEST_DATABASE_URL="postgres://localhost/koya_proposals_test?sslmode=disable" go test ./...
```

The tests use a real Postgres and stand-ins for Claude and Brevo, so they cost nothing and send nothing. Without `TEST_DATABASE_URL`, the database tests are skipped.

## Deploy to Render

1. Push this folder to its own GitHub repository, with `render.yaml` at the root.
2. In Render, choose **New > Blueprint** and select the repository.
3. Fill in the values Render asks for:
   - `ANTHROPIC_API_KEY`: from the Claude Console.
   - `SALES_ACCESS_CODE` and `APPROVER_ACCESS_CODE`: two different codes of at least 8 characters. Give both to whoever grades the project, and tell them to use a different name for each role, because nobody can approve a proposal they submitted.
   - `BREVO_API_KEY` and `EMAIL_FROM`: from a free Brevo account with a verified sender address. If you skip email, enter `none` for the key and leave the sender blank if Render allows it, or remove both entries from `render.yaml`.
4. Open the service URL and sign in.

Limits of the free plan:
- The service sleeps when idle, so the first visit can take about a minute.
- The free database is deleted 30 days after it is created. To keep data longer, set `DATABASE_URL` to a paid or external Postgres.
- Free services cannot send SMTP mail, which is why the app uses Brevo's HTTPS API.
- Render allows one free Postgres database per workspace.

If you rename the service or add a custom domain, set `APP_BASE_URL` to the public address so client links are right.
