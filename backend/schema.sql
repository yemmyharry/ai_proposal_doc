-- Applied on every start; every statement must stay idempotent.
CREATE TABLE IF NOT EXISTS proposals (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  number        bigint GENERATED ALWAYS AS IDENTITY,
  share_token   text NOT NULL UNIQUE,
  status        text NOT NULL DEFAULT 'draft'
                CHECK (status IN ('draft','in_review','changes_requested','approved','sent')),
  version       int  NOT NULL DEFAULT 1,
  intake        jsonb NOT NULL,
  gaps          jsonb NOT NULL DEFAULT '[]',
  material_used jsonb NOT NULL DEFAULT '[]',
  model         text NOT NULL DEFAULT '',
  created_by    text NOT NULL,
  submitted_by  text NOT NULL DEFAULT '',
  approved_by   text NOT NULL DEFAULT '',
  approved_at   timestamptz,
  review_note   text NOT NULL DEFAULT '',
  delivered_at  timestamptz,
  delivered_via text NOT NULL DEFAULT '',
  delivery_ref  text NOT NULL DEFAULT '',
  last_error    text NOT NULL DEFAULT '',
  generating_at timestamptz,
  sending_at    timestamptz,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now(),
  -- The approval rule also holds at the database level.
  CONSTRAINT sent_requires_approval CHECK (status NOT IN ('approved','sent') OR approved_at IS NOT NULL)
);

CREATE TABLE IF NOT EXISTS sections (
  proposal_id uuid NOT NULL REFERENCES proposals(id) ON DELETE CASCADE,
  key         text NOT NULL,
  content     text NOT NULL,
  source      text NOT NULL,
  updated_by  text NOT NULL,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (proposal_id, key)
);

-- Every version of every section, so a regeneration can always be undone.
CREATE TABLE IF NOT EXISTS section_revisions (
  id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  proposal_id uuid NOT NULL REFERENCES proposals(id) ON DELETE CASCADE,
  key         text NOT NULL,
  content     text NOT NULL,
  source      text NOT NULL,
  author      text NOT NULL,
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS section_revisions_idx ON section_revisions (proposal_id, key, id DESC);

CREATE TABLE IF NOT EXISTS materials (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  proposal_id uuid NOT NULL REFERENCES proposals(id) ON DELETE CASCADE,
  name        text NOT NULL,
  kind        text NOT NULL CHECK (kind IN ('text','pdf')),
  text        text NOT NULL DEFAULT '',
  data        bytea,
  size        int NOT NULL,
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS materials_idx ON materials (proposal_id);

-- The exact PDF that was approved. One row per approval.
CREATE TABLE IF NOT EXISTS documents (
  id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  proposal_id uuid NOT NULL REFERENCES proposals(id) ON DELETE CASCADE,
  filename    text NOT NULL,
  pdf         bytea NOT NULL,
  sha256      text NOT NULL,
  approved_by text NOT NULL,
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS documents_idx ON documents (proposal_id, id DESC);

-- Central log. Successful actions are written in the same transaction as the change itself.
CREATE TABLE IF NOT EXISTS events (
  id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  proposal_id uuid REFERENCES proposals(id) ON DELETE CASCADE,
  type        text NOT NULL,
  outcome     text NOT NULL CHECK (outcome IN ('ok','failed')),
  actor       text NOT NULL,
  role        text NOT NULL,
  detail      text NOT NULL DEFAULT '',
  request_id  text NOT NULL DEFAULT '',
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS events_idx ON events (proposal_id, id DESC);
CREATE INDEX IF NOT EXISTS events_type_idx ON events (type, created_at);

-- Added after the first release.
ALTER TABLE proposals ADD COLUMN IF NOT EXISTS outdated      jsonb   NOT NULL DEFAULT '{}';
ALTER TABLE proposals ADD COLUMN IF NOT EXISTS archived      boolean NOT NULL DEFAULT false;
ALTER TABLE proposals ADD COLUMN IF NOT EXISTS link_disabled boolean NOT NULL DEFAULT false;

-- One row per Claude request. It is written before the request starts, with a
-- cautious cost, so parallel requests cannot slip past the budget together.
CREATE TABLE IF NOT EXISTS claude_calls (
  id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  proposal_id   uuid REFERENCES proposals(id) ON DELETE SET NULL,
  kind          text NOT NULL,
  actor         text NOT NULL,
  model         text NOT NULL DEFAULT '',
  input_tokens  bigint NOT NULL DEFAULT 0,
  output_tokens bigint NOT NULL DEFAULT 0,
  cost_usd      double precision NOT NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  finished_at   timestamptz
);
CREATE INDEX IF NOT EXISTS claude_calls_idx ON claude_calls (created_at);

-- Wrong access codes, kept in the database so every server instance sees them.
CREATE TABLE IF NOT EXISTS login_failures (
  ip         text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS login_failures_idx ON login_failures (ip, created_at);

-- What the search box looks through, kept ready so a search does not unpack every intake.
ALTER TABLE proposals ADD COLUMN IF NOT EXISTS search text GENERATED ALWAYS AS (
  lower('KT-' || lpad(number::text, greatest(4, length(number::text)), '0') || ' ' || coalesce(intake->>'company_name','')
    || ' ' || coalesce(intake->>'client_name','') || ' ' || coalesce(intake->>'salesperson_name',''))) STORED;

CREATE INDEX IF NOT EXISTS proposals_tab_idx ON proposals (archived, status);
CREATE INDEX IF NOT EXISTS proposals_recent_idx ON proposals (updated_at DESC, id);
CREATE INDEX IF NOT EXISTS events_failed_idx ON events (id DESC) WHERE outcome = 'failed';

CREATE TABLE IF NOT EXISTS users (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  email         text NOT NULL UNIQUE,
  name          text NOT NULL,
  role          text NOT NULL CHECK (role IN ('salesperson','approver')),
  password_hash text NOT NULL,
  active        boolean NOT NULL DEFAULT true,
  created_at    timestamptz NOT NULL DEFAULT now()
);
-- Empty on proposals submitted before accounts existed.
ALTER TABLE proposals ADD COLUMN IF NOT EXISTS submitted_by_id text NOT NULL DEFAULT '';
