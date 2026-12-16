package auth

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	tokenKindAccess  = "access"
	tokenKindRefresh = "refresh"

	// a spent refresh token that comes again this soon is a second process of the same client that lost the race
	// for the rotation, and not a thief: it is refused, and the connection stays
	refreshRaceWindow = time.Minute
	// a connection lasts this long from its sign-in, however often it is refreshed. Then the person signs in again,
	// which somebody who has left cannot: a refresh asks nobody whether the person is still there.
	grantLifetime = 14 * 24 * time.Hour
	// a spent code is kept this long, so that its second use is seen
	spentCodeRetention = 24 * time.Hour
	unusedClientTTL    = 7 * 24 * time.Hour
	lastUseResolution  = time.Minute
)

type oauthClient struct {
	id           string
	name         string
	redirectURIs []string
}

type authorizationCode struct {
	hash          string
	grantId       string
	clientId      string
	redirectURI   string
	codeChallenge string
	email         string
	expiresAt     time.Time
}

// issuedToken is an access or a refresh token as stored: its hash, who it speaks for and the grant it belongs to.
type issuedToken struct {
	hash      string
	kind      string
	grantId   string
	clientId  string
	email     string
	expiresAt time.Time
}

type refreshOutcome int

const (
	refreshUnknown refreshOutcome = iota
	refreshRotated
	// the token was spent a moment ago, see refreshRaceWindow
	refreshRaced
	// the token was spent before: two parties hold it
	refreshReplayed
)

// oauthStore keeps what the authorization server hands out. A grant is one consent of a person to one client: the
// chain of refresh tokens that started with it and the access tokens of that chain. Only hashes are stored.
type oauthStore interface {
	registerClient(ctx context.Context, client oauthClient, now time.Time) error
	// client returns nil for an unknown id
	client(ctx context.Context, clientId string) (*oauthClient, error)

	saveCode(ctx context.Context, code authorizationCode) error
	// consumeCode marks the code spent and returns it. For a code that was spent before it returns nil and the
	// grant of the code, and for an unknown or expired one nil and "".
	consumeCode(ctx context.Context, codeHash string, now time.Time) (code *authorizationCode, replayedGrantId string, err error)

	// saveTokens starts the grant of the pair if it is new, and shortens the lives of the pair to the end of the
	// grant, see grantLifetime. It returns false and stores nothing when the grant has ended meanwhile.
	saveTokens(ctx context.Context, access *issuedToken, refresh *issuedToken, now time.Time) (bool, error)
	// accessToken returns nil for an unknown or expired token
	accessToken(ctx context.Context, tokenHash string, now time.Time) (*issuedToken, error)
	// consumeRefreshToken marks the token of this client spent and returns it when the outcome is refreshRotated,
	// and only its grant when it is refreshReplayed.
	consumeRefreshToken(ctx context.Context, tokenHash string, clientId string, now time.Time) (refreshOutcome, *issuedToken, error)

	// grantOf returns the grant and the client of a token, or "" for an unknown one
	grantOf(ctx context.Context, tokenHash string) (grantId string, clientId string, err error)
	// endGrant removes the tokens of the grant and records who ended it
	endGrant(ctx context.Context, grantId string, endedBy string, now time.Time) error

	deleteExpired(ctx context.Context, now time.Time) error
}

// capToGrant shortens the lives of the tokens to the end of their grant.
func capToGrant(grantCreatedAt time.Time, tokens ...*issuedToken) {
	end := grantCreatedAt.Add(grantLifetime)
	for _, token := range tokens {
		if token.expiresAt.After(end) {
			token.expiresAt = end
		}
	}
}

// postgresOAuthStore keeps the grants in the meta database, see db-schema/meta/mcp_oauth.sql.
type postgresOAuthStore struct {
	pool *pgxpool.Pool
}

func (s *postgresOAuthStore) registerClient(ctx context.Context, client oauthClient, now time.Time) error {
	_, err := s.pool.Exec(ctx,
		"INSERT INTO mcp_oauth_clients (client_id, client_name, redirect_uris, created_at) VALUES ($1, $2, $3, $4)",
		client.id, client.name, client.redirectURIs, now)
	return err
}

func (s *postgresOAuthStore) client(ctx context.Context, clientId string) (*oauthClient, error) {
	client := oauthClient{id: clientId}
	err := s.pool.QueryRow(ctx, "SELECT client_name, redirect_uris FROM mcp_oauth_clients WHERE client_id = $1", clientId).
		Scan(&client.name, &client.redirectURIs)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // an unknown client is not an error
	}
	if err != nil {
		return nil, err
	}
	return &client, nil
}

func (s *postgresOAuthStore) saveCode(ctx context.Context, code authorizationCode) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO mcp_oauth_codes (code_hash, grant_id, client_id, redirect_uri, code_challenge, email, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		code.hash, code.grantId, code.clientId, code.redirectURI, code.codeChallenge, code.email, code.expiresAt)
	return err
}

func (s *postgresOAuthStore) consumeCode(ctx context.Context, codeHash string, now time.Time) (*authorizationCode, string, error) {
	code := authorizationCode{hash: codeHash}
	err := s.pool.QueryRow(ctx,
		`UPDATE mcp_oauth_codes SET used_at = $2
		 WHERE code_hash = $1 AND used_at IS NULL AND expires_at > $2
		 RETURNING grant_id, client_id, redirect_uri, code_challenge, email, expires_at`,
		codeHash, now).
		Scan(&code.grantId, &code.clientId, &code.redirectURI, &code.codeChallenge, &code.email, &code.expiresAt)
	if err == nil {
		return &code, "", nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, "", err
	}

	var replayedGrantId string
	err = s.pool.QueryRow(ctx, "SELECT grant_id FROM mcp_oauth_codes WHERE code_hash = $1 AND used_at IS NOT NULL", codeHash).
		Scan(&replayedGrantId)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, "", err
	}
	return nil, replayedGrantId, nil
}

func (s *postgresOAuthStore) saveTokens(ctx context.Context, access *issuedToken, refresh *issuedToken, now time.Time) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx,
		"INSERT INTO mcp_oauth_grants (id, client_id, email, created_at) VALUES ($1, $2, $3, $4) ON CONFLICT (id) DO NOTHING",
		access.grantId, access.clientId, access.email, now)
	if err != nil {
		return false, err
	}

	// the lock makes a rotation and endGrant take turns, so that a pair is never stored for an ended grant
	var live bool
	var createdAt time.Time
	err = tx.QueryRow(ctx, "SELECT ended_at IS NULL, created_at FROM mcp_oauth_grants WHERE id = $1 FOR UPDATE", access.grantId).
		Scan(&live, &createdAt)
	if err != nil {
		return false, err
	}
	if !live {
		return false, nil
	}
	capToGrant(createdAt, access, refresh)

	for _, token := range []*issuedToken{access, refresh} {
		_, err = tx.Exec(ctx,
			`INSERT INTO mcp_oauth_tokens (token_hash, kind, grant_id, client_id, email, expires_at)
			 VALUES ($1, $2, $3, $4, $5, $6)`,
			token.hash, token.kind, token.grantId, token.clientId, token.email, token.expiresAt)
		if err != nil {
			return false, err
		}
	}
	return true, tx.Commit(ctx)
}

func (s *postgresOAuthStore) accessToken(ctx context.Context, tokenHash string, now time.Time) (*issuedToken, error) {
	token := issuedToken{hash: tokenHash, kind: tokenKindAccess}
	var lastUsedAt *time.Time
	err := s.pool.QueryRow(ctx,
		`SELECT t.grant_id, t.client_id, t.email, t.expires_at, g.last_used_at
		 FROM mcp_oauth_tokens t JOIN mcp_oauth_grants g ON g.id = t.grant_id
		 WHERE t.token_hash = $1 AND t.kind = $2 AND t.expires_at > $3 AND g.ended_at IS NULL`,
		tokenHash, tokenKindAccess, now).
		Scan(&token.grantId, &token.clientId, &token.email, &token.expiresAt, &lastUsedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // an unknown token is not an error
	}
	if err != nil {
		return nil, err
	}

	if lastUsedAt == nil || now.Sub(*lastUsedAt) >= lastUseResolution {
		// the last use is for the people who look at their connections; the call does not depend on it
		_, _ = s.pool.Exec(ctx, "UPDATE mcp_oauth_grants SET last_used_at = $2 WHERE id = $1", token.grantId, now)
	}
	return &token, nil
}

func (s *postgresOAuthStore) consumeRefreshToken(ctx context.Context, tokenHash string, clientId string, now time.Time) (refreshOutcome, *issuedToken, error) {
	token := issuedToken{hash: tokenHash, kind: tokenKindRefresh, clientId: clientId}
	err := s.pool.QueryRow(ctx,
		`UPDATE mcp_oauth_tokens SET used_at = $4
		 WHERE token_hash = $1 AND kind = $2 AND client_id = $3 AND used_at IS NULL AND expires_at > $4
		 RETURNING grant_id, email, expires_at`,
		tokenHash, tokenKindRefresh, clientId, now).
		Scan(&token.grantId, &token.email, &token.expiresAt)
	if err == nil {
		return refreshRotated, &token, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return refreshUnknown, nil, err
	}

	var usedAt time.Time
	err = s.pool.QueryRow(ctx,
		"SELECT grant_id, used_at FROM mcp_oauth_tokens WHERE token_hash = $1 AND kind = $2 AND used_at IS NOT NULL",
		tokenHash, tokenKindRefresh).
		Scan(&token.grantId, &usedAt)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return refreshUnknown, nil, nil
	case err != nil:
		return refreshUnknown, nil, err
	case now.Sub(usedAt) < refreshRaceWindow:
		return refreshRaced, nil, nil
	default:
		return refreshReplayed, &token, nil
	}
}

func (s *postgresOAuthStore) grantOf(ctx context.Context, tokenHash string) (string, string, error) {
	var grantId, clientId string
	err := s.pool.QueryRow(ctx, "SELECT grant_id, client_id FROM mcp_oauth_tokens WHERE token_hash = $1", tokenHash).
		Scan(&grantId, &clientId)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil
	}
	return grantId, clientId, err
}

func (s *postgresOAuthStore) endGrant(ctx context.Context, grantId string, endedBy string, now time.Time) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx, "UPDATE mcp_oauth_grants SET ended_at = $2, ended_by = $3 WHERE id = $1 AND ended_at IS NULL", grantId, now, endedBy)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "DELETE FROM mcp_oauth_tokens WHERE grant_id = $1", grantId); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *postgresOAuthStore) deleteExpired(ctx context.Context, now time.Time) error {
	if _, err := s.pool.Exec(ctx, "DELETE FROM mcp_oauth_codes WHERE expires_at < $1", now.Add(-spentCodeRetention)); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, "DELETE FROM mcp_oauth_tokens WHERE expires_at < $1", now); err != nil {
		return err
	}
	// a registration that nobody consented to: registration is open, so anyone can leave such rows
	_, err := s.pool.Exec(ctx,
		`DELETE FROM mcp_oauth_clients c
		 WHERE c.created_at < $1
		   AND NOT EXISTS (SELECT 1 FROM mcp_oauth_grants g WHERE g.client_id = c.client_id)
		   AND NOT EXISTS (SELECT 1 FROM mcp_oauth_codes k WHERE k.client_id = c.client_id)`,
		now.Add(-unusedClientTTL))
	return err
}
