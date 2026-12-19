CREATE TABLE IF NOT EXISTS iam_roles (
 id text PRIMARY KEY, tenant text NOT NULL
);
CREATE TABLE IF NOT EXISTS iam_permissions (
 role_id text REFERENCES iam_roles ON DELETE CASCADE, tool text NOT NULL,
 PRIMARY KEY(role_id,tool)
);
CREATE TABLE IF NOT EXISTS iam_users (
 id text PRIMARY KEY, display_name text NOT NULL, enabled boolean NOT NULL DEFAULT true
);
CREATE TABLE IF NOT EXISTS iam_user_roles (
 user_id text PRIMARY KEY REFERENCES iam_users, role_id text NOT NULL REFERENCES iam_roles
);
CREATE TABLE IF NOT EXISTS iam_credentials (
 id uuid PRIMARY KEY, user_id text NOT NULL REFERENCES iam_users,
 digest text UNIQUE NOT NULL, created timestamptz NOT NULL DEFAULT now(),
 expires timestamptz NOT NULL, revoked timestamptz
);
CREATE TABLE IF NOT EXISTS iam_sessions (
 digest text PRIMARY KEY, credential uuid NOT NULL REFERENCES iam_credentials,
 expires timestamptz NOT NULL
);
CREATE TABLE IF NOT EXISTS iam_audit (
 id bigserial PRIMARY KEY, at timestamptz NOT NULL DEFAULT now(),
 actor text NOT NULL, action text NOT NULL, target text NOT NULL, detail jsonb NOT NULL
);
CREATE INDEX IF NOT EXISTS iam_session_credential ON iam_sessions(credential);
CREATE INDEX IF NOT EXISTS iam_credential_user ON iam_credentials(user_id);

-- A coalescing outbox. Each mutation fences stale fills before committing.
CREATE TABLE IF NOT EXISTS iam_cache_outbox (
 singleton boolean PRIMARY KEY CHECK(singleton),
 namespace uuid NOT NULL DEFAULT gen_random_uuid(),
 revision uuid NOT NULL DEFAULT gen_random_uuid(),
 pending boolean NOT NULL DEFAULT true
);
INSERT INTO iam_cache_outbox(singleton) VALUES(true) ON CONFLICT DO NOTHING;
