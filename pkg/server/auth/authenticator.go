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
	// EmailDomains are the domains a dashboard user's email may have. Google signs in any Google account.
	EmailDomains []string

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
}

func NewAuthenticator(config Config) *Authenticator {
	config.SpaceURL = strings.TrimRight(config.SpaceURL, "/")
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
		return a.cached(request.Context(), "space:"+token, func(ctx context.Context) (Identity, time.Time, error) {
			return a.spaceApplication(ctx, token)
		})
	}
	if token := strings.TrimSpace(request.Header.Get(accessTokenHeader)); token != "" {
		return a.cached(request.Context(), "google:"+token, func(ctx context.Context) (Identity, time.Time, error) {
			identity, err := a.googleUser(ctx, token)
			return identity, time.Time{}, err
		})
	}
	return Identity{}, refusal("no credential")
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
	ExpiresAt     *int64 `json:"exp"`
}

// spaceApplication accepts the token of an allowlisted Space application. The claims are not verified here: they
// say whether the token is worth showing to Space, and once Space accepts the token they are what Space signed.
func (a *Authenticator) spaceApplication(ctx context.Context, token string) (Identity, time.Time, error) {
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

	if claims.PrincipalType != "SERVICE" {
		return Identity{}, expiresAt, refusal("bearer token is not a Space application token")
	}
	name, allowed := a.config.SpaceApplications[claims.Subject]
	if !allowed {
		return Identity{}, expiresAt, refusal("Space application " + claims.Subject + " is not on the allowlist")
	}
	if claims.ExpiresAt != nil {
		expiresAt = time.Unix(*claims.ExpiresAt, 0)
		if !a.config.Now().Before(expiresAt) {
			return Identity{}, expiresAt, refusal("Space token of " + name + " has expired")
		}
	}

	status, err := a.get(ctx, a.config.SpaceURL+"/api/http/permissions", token, nil)
	switch {
	case err != nil:
		return Identity{}, expiresAt, err
	case status >= 200 && status < 300:
		return Identity{Name: name, Kind: "space-application"}, expiresAt, nil
	default:
		return Identity{}, expiresAt, refusal(fmt.Sprintf("Space refused the token of %s with HTTP %d", name, status))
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
func (a *Authenticator) get(ctx context.Context, url string, token string, result any) (int, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return 0, err
	}
	request.Header.Set("Authorization", bearerPrefix+token)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "IJ-Perf/1.0")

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
