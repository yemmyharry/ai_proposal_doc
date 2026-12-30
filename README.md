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

To measure speed with 50,000 proposals, use a throwaway database and add `LOAD_TEST=1 ... go test -run TestLoad -v ./...`.

## Deploy to Railway

1. Create a project from the GitHub repository. `railway.json` sets the build, the health check and a 30-second shutdown window.
2. Add a Postgres database and set `DATABASE_URL` to `${{Postgres.DATABASE_URL}}`.
3. Set the variables in the table under **Settings**.
4. Under **Networking**, generate a domain. The app reads it from `RAILWAY_PUBLIC_DOMAIN`. For a custom domain, set `APP_BASE_URL`.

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

## Settings

| Variable | Needed | Meaning |
|---|---|---|
| `DATABASE_URL` | Yes | Postgres connection string |
| `SESSION_SECRET` | Yes | At least 32 random characters. Changing it signs everyone out. |
| `SALES_ACCESS_CODE`, `APPROVER_ACCESS_CODE` | Yes | At least 8 characters each, and different. Changing one signs out that role. |
| `ANTHROPIC_API_KEY` | For drafting | Without it, everything except writing with Claude works |
| `CLAUDE_MODEL` | No | Default `claude-opus-5-6`. `claude-sonnet-5-6` costs half as much per token. |
| `DAILY_CLAUDE_BUDGET_USD` | No | Default 2. New Claude requests stop once this is spent in 24 hours. |
| `DAILY_CLAUDE_LIMIT` | No | Default 100 requests in 24 hours |
| `BREVO_API_KEY`, `EMAIL_FROM` | For email | `EMAIL_FROM` must be a verified sender in Brevo |
| `APP_BASE_URL` | Custom domains | The address clients use |
| `CLIENT_IP_HEADER` | Other hosts | The proxy header with the visitor's address. Set for you on Railway and Render. |

## Claude cost

The Log page shows the cost of the last 24 hours and 30 days, and each draft's log entry shows its own cost. These are estimates from the tokens Claude reports and the prices in `backend/usage.go`. The Claude Console has the exact bill, and a spend limit set there is the final safeguard.

- Only **Generate** and **Regenerate** call Claude. Viewing, editing, approving, sending and copying are free.
- Regenerating one section writes less text than a full draft.
- Large PDFs cost more, because Claude reads the whole file each time.
- The cost is reserved before each request, so several people clicking at once cannot pass the limits together. A request already running may finish slightly over the budget.

## Edge cases

| Situation | What the app does |
|---|---|
| **Inputs** | |
| Details are missing or vague | Claude marks the spot and asks a question. Submission is blocked until it is resolved. |
| Pricing or timeline is blank and Claude does not mark it | The app adds the marker itself |
| The intake changes after drafting | Marks the affected sections as out of date |
| An unrelated file is attached | Claude is told to ignore irrelevant material |
| A file is empty, locked, too large, the wrong type or an old .doc | Refuses it and says what to do |
| The attachments add up to more than 15 MB | Refuses the extra file |
| **Content** | |
| A price or percentage is not in the inputs | Flags it for the salesperson and the approver |
| A price appears only in notes or a PDF, so it may be internal | Asks whether the client should see it |
| A PDF is a scan with no text | Says it could not be searched |
| TBD, `[insert date]` or `{{client_name}}` is left in the text | Blocks submission |
| The text has characters the PDF cannot show | Blocks submission and names them |
| **People** | |
| Two people edit the same section | Keeps your text, shows theirs, and lets you choose |
| The session ends, the page reloads or you click away mid-edit | Keeps the text or asks first |
| Someone approves their own proposal | Refused |
| Someone acts outside their role | Refused and logged |
| Someone guesses access codes | Blocked for 15 minutes after 10 wrong codes, without locking out anyone else |
| Another website tries to act for a signed-in user | Refused |
| **Claude** | |
| Claude is down, slow, declines or returns a bad answer | Keeps the previous text, shows the reason and logs it |
| The server restarts while Claude is writing | Says so and lets you retry |
| The budget or request limit is reached | Refuses new requests. Editing by hand still works. |
| **Delivery** | |
| Someone double-clicks Send | Sends one email |
| Brevo does not answer | Says the email may have gone out, so nobody sends it twice by accident |
| Brevo rejects the email | Keeps the proposal approved, shows the reason and lets you send it again |
| The email goes out but saving fails | Says not to resend, and gives the message ID |
| The app does not know its public address | Refuses to email a link the client could not open |
| It went to the wrong person | The salesperson can turn off the link |
| It needs changes after delivery | Makes a copy that needs its own approval |
| **System** | |
| The log entry cannot be saved | The change is undone too, so there are no unlogged changes |
| Several servers start at once | They take turns updating the database |
| One request crashes | Only that request fails, and the cause is logged with its request ID |

## Scaling

The server keeps no state in memory, so you can run several instances against one database. Each uses up to 10 connections; add `pool_max_conns=20` to `DATABASE_URL` to change that. Lists and the log load in pages, search runs in the database, and uploaded files are read only when Claude needs them. At most 8 Claude requests run at once across all instances.

## Operations

- **Backups:** everything, including uploads and approved PDFs, is in Postgres. Turn on your host's daily backups and try a restore.
- **Monitoring:** point an uptime check at `/healthz`, which also tests the database. Logs are JSON, and every error a user sees has a request ID you can search for.
- **Brevo IP blocking:** Brevo can refuse requests from addresses it does not know, and your host may change the server's address. For real use, get a fixed outgoing IP and authorize it in Brevo under **Security > Authorized IPs**.
- **Updates:** database changes are applied on start and are safe to repeat.

## Known limits

- **Sign-in uses one shared code per role and a typed name.** Someone with both codes could approve their own work under another name, and one person's access cannot be removed without changing the code for everyone. Add real accounts before using this with a full team.
- Brevo accepting an email does not prove it arrived. Bounces show up in Brevo, not here.
- Archiving hides a proposal but does not delete it. Deleting a client's personal data has to be done in the database.
- Automated tests use stand-ins for Claude and Brevo.
