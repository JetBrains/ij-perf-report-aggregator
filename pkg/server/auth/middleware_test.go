package auth

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	allowedClientId = "11111111-2222-4333-8444-555555555555"
	goodSpaceSecret = "accepted-by-space"
)

// providers stands for Space and Google: Space accepts a token that ends with goodSpaceSecret, Google answers the
// user set for the token.
type providers struct {
	server      *httptest.Server
	spaceCalls  atomic.Int32
	googleCalls atomic.Int32
	googleUsers map[string]UserInfo
	// set to answer every request with this status
	failWith atomic.Int32
}

func newProviders(t *testing.T) *providers {
	t.Helper()
	p := &providers{googleUsers: map[string]UserInfo{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/http/permissions", func(w http.ResponseWriter, r *http.Request) {
		p.spaceCalls.Add(1)
		if status := p.failWith.Load(); status != 0 {
			w.WriteHeader(int(status))
			return
		}
		token := r.Header.Get("Authorization")
		if len(token) < len(goodSpaceSecret) || token[len(token)-len(goodSpaceSecret):] != goodSpaceSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte("{}"))
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		p.googleCalls.Add(1)
		if status := p.failWith.Load(); status != 0 {
			w.WriteHeader(int(status))
			return
		}
		user, ok := p.googleUsers[r.Header.Get("Authorization")[len(bearerPrefix):]]
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if err := json.NewEncoder(w).Encode(user); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	p.server = httptest.NewServer(mux)
	t.Cleanup(p.server.Close)
	return p
}

func (p *providers) config(mode Mode) Config {
	return Config{
		Mode:              mode,
		SpaceURL:          p.server.URL,
		SpaceApplications: map[string]string{allowedClientId: "authenticator"},
		EmailDomains:      []string{"jetbrains.com"},
		GoogleUserInfoURL: p.server.URL + "/userinfo",
	}
}

func spaceToken(t *testing.T, claims map[string]any, signature string) string {
	t.Helper()
	payload, err := json.Marshal(claims)
	require.NoError(t, err)
	return "eyJhbGciOiJSUzUxMiJ9." + base64.RawURLEncoding.EncodeToString(payload) + "." + signature
}

func serviceToken(t *testing.T, signature string) string {
	t.Helper()
	return spaceToken(t, map[string]any{"principal_type": "SERVICE", "sub": allowedClientId}, signature)
}

func bearer(token string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
}

func googleHeader(token string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set(accessTokenHeader, token) }
}

// call sends one request through the middleware and reports the status and whether the handler behind it ran.
func call(t *testing.T, config Config, path string, prepare ...func(*http.Request)) (int, bool) {
	t.Helper()
	middleware := NewMiddleware(config, func(path string) bool { return path == "/api/metrics" })
	require.NotNil(t, middleware)
	return callThrough(middleware, path, prepare...)
}

func callThrough(middleware func(http.Handler) http.Handler, path string, prepare ...func(*http.Request)) (int, bool) {
	reached := false
	handler := middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	}))
	request := httptest.NewRequest(http.MethodGet, path, http.NoBody)
	for _, p := range prepare {
		p(request)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder.Code, reached
}

func TestOffModeInstallsNothing(t *testing.T) {
	t.Parallel()
	assert.Nil(t, NewMiddleware(Config{Mode: ModeOff}, func(string) bool { return false }))
	assert.Nil(t, NewMiddleware(Config{}, func(string) bool { return false }))
}

func TestEnforceRejectsRequestWithoutCredential(t *testing.T) {
	t.Parallel()
	p := newProviders(t)

	middleware := NewMiddleware(p.config(ModeEnforce), func(string) bool { return false })
	handler := middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the handler must not run")
	}))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/meta/teamcity/startBisect", http.NoBody))

	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
	assert.Equal(t, "Bearer", recorder.Header().Get("WWW-Authenticate"))
}

func TestLogModeLetsEveryRequestThrough(t *testing.T) {
	t.Parallel()
	p := newProviders(t)

	status, reached := call(t, p.config(ModeLog), "/api/q/payload")
	assert.Equal(t, http.StatusOK, status)
	assert.True(t, reached)

	status, reached = call(t, p.config(ModeLog), "/api/q/payload", bearer(serviceToken(t, "refused-by-space")))
	assert.Equal(t, http.StatusOK, status)
	assert.True(t, reached)

	p.failWith.Store(http.StatusBadGateway)
	status, reached = call(t, p.config(ModeLog), "/api/q/payload", bearer(serviceToken(t, goodSpaceSecret)))
	assert.Equal(t, http.StatusOK, status)
	assert.True(t, reached)
}

func TestExemptPathStaysOpen(t *testing.T) {
	t.Parallel()
	p := newProviders(t)

	status, reached := call(t, p.config(ModeEnforce), "/api/metrics")
	assert.Equal(t, http.StatusOK, status)
	assert.True(t, reached)
}

func TestSpaceApplicationToken(t *testing.T) {
	t.Parallel()
	past := time.Now().Add(-time.Hour).Unix()

	service := map[string]any{"principal_type": "SERVICE", "sub": allowedClientId}

	cases := map[string]struct {
		// the claims and the signature of a JWT, or a raw token when there are no claims
		claims     map[string]any
		signature  string
		wantStatus int
		// whether Space is asked: a token that cannot be accepted must not cost a call
		wantSpaceCalls int32
	}{
		"allowlisted application accepted by Space": {
			claims:         service,
			signature:      goodSpaceSecret,
			wantStatus:     http.StatusOK,
			wantSpaceCalls: 1,
		},
		"allowlisted application refused by Space": {
			claims:         service,
			signature:      "forged",
			wantStatus:     http.StatusUnauthorized,
			wantSpaceCalls: 1,
		},
		"application off the allowlist": {
			claims:     map[string]any{"principal_type": "SERVICE", "sub": "another-application"},
			signature:  goodSpaceSecret,
			wantStatus: http.StatusUnauthorized,
		},
		"user token": {
			claims:     map[string]any{"principal_type": "USER", "sub": allowedClientId},
			signature:  goodSpaceSecret,
			wantStatus: http.StatusUnauthorized,
		},
		"expired token": {
			claims:     map[string]any{"principal_type": "SERVICE", "sub": allowedClientId, "exp": past},
			signature:  goodSpaceSecret,
			wantStatus: http.StatusUnauthorized,
		},
		"not a JWT": {
			signature:  goodSpaceSecret,
			wantStatus: http.StatusUnauthorized,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newProviders(t)

			token := tc.signature
			if tc.claims != nil {
				token = spaceToken(t, tc.claims, tc.signature)
			}

			status, reached := call(t, p.config(ModeEnforce), "/api/meta/grafanaViews", bearer(token))

			assert.Equal(t, tc.wantStatus, status)
			assert.Equal(t, tc.wantStatus == http.StatusOK, reached)
			assert.Equal(t, tc.wantSpaceCalls, p.spaceCalls.Load())
		})
	}
}

func TestGoogleAccessToken(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		user       *UserInfo
		wantStatus int
	}{
		"JetBrains user": {
			user:       &UserInfo{Email: "Jane.Doe@JetBrains.com", VerifiedEmail: true},
			wantStatus: http.StatusOK,
		},
		"personal account": {
			user:       &UserInfo{Email: "jane.doe@gmail.com", VerifiedEmail: true},
			wantStatus: http.StatusUnauthorized,
		},
		"lookalike domain": {
			user:       &UserInfo{Email: "jane.doe@notjetbrains.com", VerifiedEmail: true},
			wantStatus: http.StatusUnauthorized,
		},
		"unverified email": {
			user:       &UserInfo{Email: "jane.doe@jetbrains.com"},
			wantStatus: http.StatusUnauthorized,
		},
		"token unknown to Google": {
			wantStatus: http.StatusUnauthorized,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newProviders(t)
			if tc.user != nil {
				p.googleUsers["google-token"] = *tc.user
			}

			status, reached := call(t, p.config(ModeEnforce), "/api/q/payload", googleHeader("google-token"))

			assert.Equal(t, tc.wantStatus, status)
			assert.Equal(t, tc.wantStatus == http.StatusOK, reached)
		})
	}
}

func TestUnavailableProviderAnswers503AndIsNotCached(t *testing.T) {
	t.Parallel()
	p := newProviders(t)
	middleware := NewMiddleware(p.config(ModeEnforce), func(string) bool { return false })
	token := bearer(serviceToken(t, goodSpaceSecret))

	p.failWith.Store(http.StatusBadGateway)
	status, reached := callThrough(middleware, "/api/q/payload", token)
	assert.Equal(t, http.StatusServiceUnavailable, status)
	assert.False(t, reached)

	p.failWith.Store(0)
	status, reached = callThrough(middleware, "/api/q/payload", token)
	assert.Equal(t, http.StatusOK, status)
	assert.True(t, reached)
}

func TestAnswerIsCachedUntilItExpires(t *testing.T) {
	t.Parallel()
	p := newProviders(t)
	now := time.Now()
	config := p.config(ModeEnforce)
	config.Now = func() time.Time { return now }
	middleware := NewMiddleware(config, func(string) bool { return false })

	accepted := bearer(serviceToken(t, goodSpaceSecret))
	refused := bearer(serviceToken(t, "forged"))

	for range 3 {
		status, _ := callThrough(middleware, "/api/q/payload", accepted)
		assert.Equal(t, http.StatusOK, status)
		status, _ = callThrough(middleware, "/api/q/payload", refused)
		assert.Equal(t, http.StatusUnauthorized, status)
	}
	assert.Equal(t, int32(2), p.spaceCalls.Load(), "one question per token")

	now = now.Add(refusedTTL + time.Second)
	_, _ = callThrough(middleware, "/api/q/payload", accepted)
	_, _ = callThrough(middleware, "/api/q/payload", refused)
	assert.Equal(t, int32(3), p.spaceCalls.Load(), "only the refusal has expired")

	now = now.Add(acceptedTTL)
	_, _ = callThrough(middleware, "/api/q/payload", accepted)
	assert.Equal(t, int32(4), p.spaceCalls.Load())
}

func TestConfigFromEnv(t *testing.T) {
	t.Setenv("AUTH_MODE", "Log")
	t.Setenv("AUTH_SPACE_APPLICATIONS", "authenticator="+allowedClientId+", detector = abc ")
	t.Setenv("AUTH_EMAIL_DOMAINS", "")
	t.Setenv("AUTH_SPACE_URL", "")

	config, err := ConfigFromEnv()
	require.NoError(t, err)
	assert.Equal(t, ModeLog, config.Mode)
	assert.Equal(t, map[string]string{allowedClientId: "authenticator", "abc": "detector"}, config.SpaceApplications)
	assert.Equal(t, []string{"jetbrains.com"}, config.EmailDomains)
	assert.Equal(t, "https://jetbrains.team", config.SpaceURL)

	t.Setenv("AUTH_MODE", "")
	config, err = ConfigFromEnv()
	require.NoError(t, err)
	assert.Equal(t, ModeOff, config.Mode)

	t.Setenv("AUTH_MODE", "strict")
	_, err = ConfigFromEnv()
	require.Error(t, err)

	t.Setenv("AUTH_MODE", "log")
	t.Setenv("AUTH_SPACE_APPLICATIONS", allowedClientId)
	_, err = ConfigFromEnv()
	require.Error(t, err)
}

func TestRouteOf(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "/api/q/*", routeOf("/api/q/KLUv_SAxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"))
	assert.Equal(t, "/api/meta/grafanaViews", routeOf("/api/meta/grafanaViews/uniqueUsers"))
	assert.Equal(t, "/api/mcp", routeOf("/api/mcp"))
}
