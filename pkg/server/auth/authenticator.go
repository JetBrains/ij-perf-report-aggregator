package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	// the Google access token of the signed-in user; oauth2-proxy sets it on the dashboard host
	accessTokenHeader = "X-Auth-Request-Access-Token"
	bearerPrefix      = "Bearer "

	googleUserInfoURL = "https://www.googleapis.com/oauth2/v2/userinfo"
	userAgent         = "IJ-Perf/1.0"

	spaceProfileFields = "username,emails(email,blocked)"
	// the Space access token of IJ Perf itself is dropped this long before it ends
	accessTokenMargin = time.Minute

	acceptedTTL     = 5 * time.Minute
	refusedTTL      = time.Minute
	maxCacheEntries = 10_000
)

// errUnavailable means that Space or Google could not be asked. Such a request is answered with 503 and not with
// 401, so that a client does not throw away a credential that is good.
var errUnavailable = errors.New("identity provider is unavailable")

// refusal is the reason a credential was not accepted. It goes to the log and never to the caller.
type refusal string

func (r refusal) Error() string { return string(r) }

// Identity is who sent a request: a Space application by its allowlist name, or a person by email.
type Identity struct {
	Name string
	Kind string
}

type Config struct {
	Mode Mode
	// SpaceURL is the Space organization that issues the application tokens.
	SpaceURL string
	// SpaceApplications maps the client id of each Space application that may call the API to a name for the log.
	SpaceApplications map[string]string
	// SpaceSignInClientId is the Space application people sign in through. A user token is accepted only if it was
	// created through this application, and only when SpaceClientSecret is set too.
	SpaceSignInClientId string
	// SpaceUserApplications maps the client id of each other Space application whose sign-in is accepted to a name
	// for the log: a person who signed in to that application's tool sends the same token to IJ Perf.
	SpaceUserApplications map[string]string
	// SpaceClientSecret is the secret of that application. With it IJ Perf reads the profile of a token's user:
	// the token itself has an empty scope and may not.
	SpaceClientSecret string
	// EmailDomains are the domains a person's email may have. Google signs in any Google account.
	EmailDomains []string
	// OAuthIssuer is the origin of the API host and OAuthAuthorizeOrigin the origin of the dashboard host. With
	// both set, MCP clients sign in through OAuthServer.
	OAuthIssuer          string
	OAuthAuthorizeOrigin string
	// OAuthLocalUser is an email the authorize page takes as the signed-in person when the request comes from this
	// machine. It stands for oauth2-proxy when the backend runs on a developer's machine, and is never set in a
	// deployment.
	OAuthLocalUser string
	// EnforcedPaths are path prefixes that answer 401 in ModeLog too, so that one endpoint can be closed before
	// the rest.
	EnforcedPaths []string

	// overridden in tests
	GoogleUserInfoURL string
	HTTPClient        *http.Client
	Now               func() time.Time
}

type cachedAnswer struct {
	identity  Identity
	refusal   refusal
	expiresAt time.Time
}

// Authenticator decides who sent a request. It asks Space or Google about each credential and keeps the answer,
// by the hash of the credential, so that the many requests of one page cost one question.
type Authenticator struct {
	config Config

	mu      sync.Mutex
	answers map[string]cachedAnswer
	flights singleflight.Group

	// set by OAuthServer; nil when MCP clients cannot sign in
	oauth oauthStore

	accessMu        sync.Mutex
	accessToken     string
	accessExpiresAt time.Time
}

func NewAuthenticator(config Config) *Authenticator {
	config.SpaceURL = strings.TrimRight(config.SpaceURL, "/")
	config.OAuthIssuer = strings.TrimRight(config.OAuthIssuer, "/")
	config.OAuthAuthorizeOrigin = strings.TrimRight(config.OAuthAuthorizeOrigin, "/")
	if config.GoogleUserInfoURL == "" {
		config.GoogleUserInfoURL = googleUserInfoURL
	}
	if config.HTTPClient == nil {
		config.HTTPClient = &http.Client{Timeout: 5 * time.Second}
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	return &Authenticator{config: config, answers: make(map[string]cachedAnswer)}
}

// Authenticate returns the caller, a refusal, or errUnavailable.
func (a *Authenticator) Authenticate(request *http.Request) (Identity, error) {
	if authorization := strings.TrimSpace(request.Header.Get("Authorization")); authorization != "" {
		if len(authorization) <= len(bearerPrefix) || !strings.EqualFold(authorization[:len(bearerPrefix)], bearerPrefix) {
			return Identity{}, refusal("authorization is not a bearer token")
		}
		token := strings.TrimSpace(authorization[len(bearerPrefix):])
		if strings.HasPrefix(token, accessTokenPrefix) {
			return a.mcpConnection(request.Context(), token)
		}
		return a.cached(request.Context(), "space:"+token, func(ctx context.Context) (Identity, time.Time, error) {
			return a.spaceToken(ctx, token)
		})
	}
	return a.googleIdentity(request)
}

// OAuthEnabled tells whether MCP clients can sign in.
func (a *Authenticator) OAuthEnabled() bool {
	return a.config.OAuthIssuer != "" && a.config.OAuthAuthorizeOrigin != ""
}

// googleIdentity is the person oauth2-proxy signed in on the dashboard host.
func (a *Authenticator) googleIdentity(request *http.Request) (Identity, error) {
	if token := strings.TrimSpace(request.Header.Get(accessTokenHeader)); token != "" {
		return a.cached(request.Context(), "google:"+token, func(ctx context.Context) (Identity, time.Time, error) {
			identity, err := a.googleUser(ctx, token)
			return identity, time.Time{}, err
		})
	}
	return Identity{}, refusal("no credential")
}

// mcpConnection accepts an access token of OAuthServer. The answer is not kept: the store is our own database, and
// a connection that was ended must stop working at once.
func (a *Authenticator) mcpConnection(ctx context.Context, token string) (Identity, error) {
	if a.oauth == nil {
		return Identity{}, refusal("MCP sign-in is not configured")
	}
	stored, err := a.oauth.accessToken(ctx, hashCredential(token), a.config.Now())
	switch {
	case err != nil:
		return Identity{}, fmt.Errorf("%w: %w", errUnavailable, err)
	case stored == nil:
		return Identity{}, refusal("MCP access token is unknown, expired or of an ended connection")
	}
	return Identity{Name: stored.email, Kind: "mcp-connection"}, nil
}

func isUnavailable(err error) bool {
	return errors.Is(err, errUnavailable)
}

// cached runs verify once per credential; verify also returns when the credential itself expires, if it says so.
func (a *Authenticator) cached(ctx context.Context, credential string, verify func(context.Context) (Identity, time.Time, error)) (Identity, error) {
	sum := sha256.Sum256([]byte(credential))
	key := base64.RawURLEncoding.EncodeToString(sum[:])

	if answer, ok := a.lookup(key); ok {
		return answer.result()
	}

	result, err, _ := a.flights.Do(key, func() (any, error) {
		// not the context of the request: the answer is shared with every request that waits for it
		verifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()

		identity, credentialExpiresAt, err := verify(verifyCtx)
		answer := cachedAnswer{identity: identity}
		ttl := acceptedTTL
		if err != nil {
			reason, isRefusal := errors.AsType[refusal](err)
			if !isRefusal {
				return nil, err
			}
			answer.refusal = reason
			ttl = refusedTTL
		}
		answer.expiresAt = a.config.Now().Add(ttl)
		if !credentialExpiresAt.IsZero() && credentialExpiresAt.Before(answer.expiresAt) {
			answer.expiresAt = credentialExpiresAt
		}
		a.store(key, answer)
		return answer, nil
	})
	if err != nil {
		return Identity{}, err
	}
	answer, _ := result.(cachedAnswer)
	return answer.result()
}

func (c cachedAnswer) result() (Identity, error) {
	if c.refusal != "" {
		return Identity{}, c.refusal
	}
	return c.identity, nil
}

func (a *Authenticator) lookup(key string) (cachedAnswer, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	answer, ok := a.answers[key]
	if !ok || !a.config.Now().Before(answer.expiresAt) {
		return cachedAnswer{}, false
	}
	return answer, true
}

func (a *Authenticator) store(key string, answer cachedAnswer) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.answers) >= maxCacheEntries {
		now := a.config.Now()
		for k, v := range a.answers {
			if !now.Before(v.expiresAt) {
				delete(a.answers, k)
			}
		}
	}
	if len(a.answers) < maxCacheEntries {
		a.answers[key] = answer
	}
}

type spaceClaims struct {
	PrincipalType string `json:"principal_type"`
	Subject       string `json:"sub"`
	Issuer        string `json:"iss"`
	Audience      string `json:"aud"`
	ExpiresAt     *int64 `json:"exp"`
}

// spaceToken accepts the token of an allowlisted Space application or of a person who signed in through the
// sign-in application or an application of SpaceUserApplications. The claims are not verified here: they say whether the token is worth showing to Space, and
// once Space accepts the token they are what Space signed.
func (a *Authenticator) spaceToken(ctx context.Context, token string) (Identity, time.Time, error) {
	var expiresAt time.Time

	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return Identity{}, expiresAt, refusal("bearer token is not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return Identity{}, expiresAt, refusal("bearer token has an unreadable payload")
	}
	var claims spaceClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return Identity{}, expiresAt, refusal("bearer token has an unreadable payload")
	}

	var owner string
	switch claims.PrincipalType {
	case "SERVICE":
		name, allowed := a.config.SpaceApplications[claims.Subject]
		if !allowed {
			return Identity{}, expiresAt, refusal("Space application " + claims.Subject + " is not on the allowlist")
		}
		owner = name
	case "USER":
		switch {
		case a.config.SpaceSignInClientId == "" || a.config.SpaceClientSecret == "":
			return Identity{}, expiresAt, refusal("Space user tokens are not configured")
		case strings.TrimRight(claims.Issuer, "/") != a.config.SpaceURL:
			return Identity{}, expiresAt, refusal("Space user token is of another Space")
		case claims.Audience != a.config.SpaceSignInClientId && a.config.SpaceUserApplications[claims.Audience] == "":
			return Identity{}, expiresAt, refusal("Space user token was not created through an accepted sign-in application")
		case claims.Subject == "":
			return Identity{}, expiresAt, refusal("Space user token names no user")
		}
		owner = "user " + claims.Subject
	default:
		return Identity{}, expiresAt, refusal("bearer token is not a Space application or user token")
	}

	if claims.ExpiresAt != nil {
		expiresAt = time.Unix(*claims.ExpiresAt, 0)
		if !a.config.Now().Before(expiresAt) {
			return Identity{}, expiresAt, refusal("Space token of " + owner + " has expired")
		}
	}

	status, err := a.get(ctx, a.config.SpaceURL+"/api/http/permissions", token, nil)
	switch {
	case err != nil:
		return Identity{}, expiresAt, err
	case status < 200 || status >= 300:
		return Identity{}, expiresAt, refusal(fmt.Sprintf("Space refused the token of %s with HTTP %d", owner, status))
	case claims.PrincipalType == "SERVICE":
		return Identity{Name: owner, Kind: "space-application"}, expiresAt, nil
	}

	identity, err := a.spaceUser(ctx, claims.Subject)
	return identity, expiresAt, err
}

type spaceProfile struct {
	Username string `json:"username"`
	Emails   []struct {
		Email   string `json:"email"`
		Blocked bool   `json:"blocked"`
	} `json:"emails"`
}

// spaceUser reads the profile as the Space application of IJ Perf, which has the right to view member profiles.
// The person is the first email of the profile that is not blocked and is of an allowed domain.
func (a *Authenticator) spaceUser(ctx context.Context, profileId string) (Identity, error) {
	accessToken, err := a.spaceAccessToken(ctx)
	if err != nil {
		return Identity{}, err
	}

	var profile spaceProfile
	profileURL := a.config.SpaceURL + "/api/http/team-directory/profiles/id:" + url.PathEscape(profileId) +
		"?$fields=" + url.QueryEscape(spaceProfileFields)
	status, err := a.get(ctx, profileURL, accessToken, &profile)
	switch {
	case err != nil:
		return Identity{}, err
	case status == http.StatusNotFound:
		return Identity{}, refusal("Space has no profile " + profileId)
	case status < 200 || status >= 300:
		// the token of IJ Perf itself was refused, or its right to view profiles is not granted
		if status == http.StatusUnauthorized {
			a.dropSpaceAccessToken(accessToken)
		}
		return Identity{}, fmt.Errorf("%w: Space gave no profile, HTTP %d", errUnavailable, status)
	}

	for _, entry := range profile.Emails {
		email := strings.ToLower(strings.TrimSpace(entry.Email))
		_, domain, hasDomain := strings.Cut(email, "@")
		if !entry.Blocked && hasDomain && a.isAllowedDomain(domain) {
			return Identity{Name: email, Kind: "space-user"}, nil
		}
	}
	return Identity{}, refusal("Space user " + profile.Username + " has no email of an allowed domain")
}

// spaceAccessToken buys an access token with the client credentials of IJ Perf and keeps it until shortly before
// it ends.
func (a *Authenticator) spaceAccessToken(ctx context.Context) (string, error) {
	a.accessMu.Lock()
	defer a.accessMu.Unlock()

	now := a.config.Now()
	if a.accessToken != "" && now.Before(a.accessExpiresAt) {
		return a.accessToken, nil
	}

	form := url.Values{"grant_type": {"client_credentials"}, "scope": {"**"}}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, a.config.SpaceURL+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	request.SetBasicAuth(a.config.SpaceSignInClientId, a.config.SpaceClientSecret)
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", userAgent)

	response, err := a.config.HTTPClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("%w: %w", errUnavailable, err)
	}
	defer response.Body.Close()

	var granted struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
		// a wrong secret is a fault of the deployment and not of the caller, so it is not a refusal
		return "", fmt.Errorf("%w: Space gave IJ Perf no access token, HTTP %d", errUnavailable, response.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&granted); err != nil || granted.AccessToken == "" {
		return "", fmt.Errorf("%w: Space sent an unreadable access token answer", errUnavailable)
	}

	a.accessToken = granted.AccessToken
	a.accessExpiresAt = now.Add(time.Duration(granted.ExpiresIn)*time.Second - accessTokenMargin)
	return a.accessToken, nil
}

func (a *Authenticator) dropSpaceAccessToken(token string) {
	a.accessMu.Lock()
	defer a.accessMu.Unlock()
	if a.accessToken == token {
		a.accessToken = ""
	}
}

// googleUser resolves the email from Google and does not trust a header for it: only the token is a credential.
func (a *Authenticator) googleUser(ctx context.Context, token string) (Identity, error) {
	var user UserInfo
	status, err := a.get(ctx, a.config.GoogleUserInfoURL, token, &user)
	switch {
	case err != nil:
		return Identity{}, err
	case status < 200 || status >= 300:
		return Identity{}, refusal(fmt.Sprintf("Google refused the access token with HTTP %d", status))
	}

	email := strings.ToLower(strings.TrimSpace(user.Email))
	_, domain, hasDomain := strings.Cut(email, "@")
	switch {
	case !hasDomain || !user.VerifiedEmail:
		return Identity{}, refusal("Google account has no verified email")
	case !a.isAllowedDomain(domain):
		return Identity{}, refusal("email domain " + domain + " is not allowed")
	}
	return Identity{Name: email, Kind: "google-user"}, nil
}

func (a *Authenticator) isAllowedDomain(domain string) bool {
	for _, allowed := range a.config.EmailDomains {
		if strings.EqualFold(strings.TrimPrefix(strings.TrimSpace(allowed), "@"), domain) {
			return true
		}
	}
	return false
}

// get returns errUnavailable when the provider cannot answer, and decodes a 2xx body into result if it is set.
func (a *Authenticator) get(ctx context.Context, target string, token string, result any) (int, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, http.NoBody)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", bearerPrefix+token)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", userAgent)

	response, err := a.config.HTTPClient.Do(request)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", errUnavailable, err)
	}
	defer response.Body.Close()

	if response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= http.StatusInternalServerError {
		return 0, fmt.Errorf("%w: %s answered HTTP %d", errUnavailable, request.URL.Host, response.StatusCode)
	}
	if result != nil && response.StatusCode >= 200 && response.StatusCode < 300 {
		if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(result); err != nil {
			return 0, fmt.Errorf("%w: %s sent an unreadable answer: %w", errUnavailable, request.URL.Host, err)
		}
		return response.StatusCode, nil
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
	return response.StatusCode, nil
}
