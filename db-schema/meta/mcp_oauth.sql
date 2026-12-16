-- The sign-in of MCP clients (AT-5867), see pkg/server/auth/oauth.go. Only SHA-256 hashes of codes and tokens are
-- stored, so a dump of these tables is not a set of live credentials.

-- An MCP client that registered itself (RFC 7591). Registration is open and grants nothing by itself.
CREATE TABLE mcp_oauth_clients
(
  client_id     TEXT        NOT NULL PRIMARY KEY,
  client_name   TEXT        NOT NULL,
  redirect_uris TEXT[]      NOT NULL,
  created_at    TIMESTAMPTZ NOT NULL
);

-- One consent of a person to one client: the chain of refresh tokens that started with it. A row is kept after the
-- grant ends; ended_by is client, code_reuse or refresh_reuse.
CREATE TABLE mcp_oauth_grants
(
  id           TEXT        NOT NULL PRIMARY KEY,
  client_id    TEXT        NOT NULL,
  email        TEXT        NOT NULL,
  created_at   TIMESTAMPTZ NOT NULL,
  last_used_at TIMESTAMPTZ,
  ended_at     TIMESTAMPTZ,
  ended_by     TEXT
);

CREATE INDEX idx_mcp_oauth_grants_client_id
  ON mcp_oauth_grants (client_id);

-- An authorization code. It lives a minute and is spent once; a spent one is kept for a day so that its second use
-- is seen.
CREATE TABLE mcp_oauth_codes
(
  code_hash      TEXT        NOT NULL PRIMARY KEY,
  grant_id       TEXT        NOT NULL,
  client_id      TEXT        NOT NULL,
  redirect_uri   TEXT        NOT NULL,
  code_challenge TEXT        NOT NULL,
  email          TEXT        NOT NULL,
  expires_at     TIMESTAMPTZ NOT NULL,
  used_at        TIMESTAMPTZ
);

CREATE INDEX idx_mcp_oauth_codes_client_id
  ON mcp_oauth_codes (client_id);

-- An access token (kind = access, an hour) or a refresh token (kind = refresh, 30 days, spent once). Neither outlives
-- its grant, which ends 14 days after created_at.
CREATE TABLE mcp_oauth_tokens
(
  token_hash TEXT        NOT NULL PRIMARY KEY,
  kind       TEXT        NOT NULL,
  grant_id   TEXT        NOT NULL,
  client_id  TEXT        NOT NULL,
  email      TEXT        NOT NULL,
  expires_at TIMESTAMPTZ NOT NULL,
  used_at    TIMESTAMPTZ
);

CREATE INDEX idx_mcp_oauth_tokens_grant_id
  ON mcp_oauth_tokens (grant_id);

CREATE INDEX idx_mcp_oauth_tokens_expires_at
  ON mcp_oauth_tokens (expires_at);
