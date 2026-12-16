package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testIssuer          = "https://api.example.test"
	testAuthorizeOrigin = "https://dashboard.example.test"
	// a client that returns to a web address is one a person has to allow on the consent page
	testRedirectURI     = "https://agent.example.test/callback"
	loopbackRedirectURI = "http://localhost:53124/callback"
	testVerifier        = "a-code-verifier-that-only-the-client-knows-0123456789"
	googleToken         = "google-token-of-jane"
	janeEmail           = "jane.doe@jetbrains.com"
)

// memoryOAuthStore is the store of the tests; TestPostgresOAuthStore holds the real one to the same behavior.
type memoryOAuthStore struct {
	mu      sync.Mutex
	clients map[string]oauthClient
	codes   map[string]*memoryCode
	tokens  map[string]*memoryToken
	// the grants that ended, by id
	ended map[string]string
	// when each grant started
	created map[string]time.Time
}

type memoryCode struct {
	authorizationCode

	usedAt time.Time
}

type memoryToken struct {
	issuedToken

	usedAt time.Time
}

func newMemoryOAuthStore() *memoryOAuthStore {
	return &memoryOAuthStore{
		clients: map[string]oauthClient{},
		codes:   map[string]*memoryCode{},
		tokens:  map[string]*memoryToken{},
		ended:   map[string]string{},
		created: map[string]time.Time{},
	}
}

func (s *memoryOAuthStore) registerClient(_ context.Context, client oauthClient, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clients[client.id] = client
	return nil
}

func (s *memoryOAuthStore) client(_ context.Context, clientId string) (*oauthClient, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	client, ok := s.clients[clientId]
	if !ok {
		return nil, nil //nolint:nilnil // as the real store
	}
	return &client, nil
}

func (s *memoryOAuthStore) saveCode(_ context.Context, code authorizationCode) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.codes[code.hash] = &memoryCode{authorizationCode: code}
	return nil
}

func (s *memoryOAuthStore) consumeCode(_ context.Context, codeHash string, now time.Time) (*authorizationCode, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	code, ok := s.codes[codeHash]
	switch {
	case !ok:
		return nil, "", nil
	case !code.usedAt.IsZero():
		return nil, code.grantId, nil
	case !now.Before(code.expiresAt):
		return nil, "", nil
	}
	code.usedAt = now
	return &code.authorizationCode, "", nil
}

func (s *memoryOAuthStore) saveTokens(_ context.Context, access *issuedToken, refresh *issuedToken, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ended := s.ended[access.grantId]; ended {
		return false, nil
	}
	if _, started := s.created[access.grantId]; !started {
		s.created[access.grantId] = now
	}
	capToGrant(s.created[access.grantId], access, refresh)
	s.tokens[access.hash] = &memoryToken{issuedToken: *access}
	s.tokens[refresh.hash] = &memoryToken{issuedToken: *refresh}
	return true, nil
}

func (s *memoryOAuthStore) accessToken(_ context.Context, tokenHash string, now time.Time) (*issuedToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	token, ok := s.tokens[tokenHash]
	if !ok || token.kind != tokenKindAccess || !now.Before(token.expiresAt) {
		return nil, nil //nolint:nilnil // as the real store
	}
	return &token.issuedToken, nil
}

func (s *memoryOAuthStore) consumeRefreshToken(_ context.Context, tokenHash string, clientId string, now time.Time) (refreshOutcome, *issuedToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	token, ok := s.tokens[tokenHash]
	switch {
	case !ok || token.kind != tokenKindRefresh:
		return refreshUnknown, nil, nil
	case !token.usedAt.IsZero() && now.Sub(token.usedAt) < refreshRaceWindow:
		return refreshRaced, nil, nil
	case !token.usedAt.IsZero():
		return refreshReplayed, &token.issuedToken, nil
	case token.clientId != clientId || !now.Before(token.expiresAt):
		return refreshUnknown, nil, nil
	}
	token.usedAt = now
	return refreshRotated, &token.issuedToken, nil
}

func (s *memoryOAuthStore) grantOf(_ context.Context, tokenHash string) (string, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	token, ok := s.tokens[tokenHash]
	if !ok {
		return "", "", nil
	}
	return token.grantId, token.clientId, nil
}

func (s *memoryOAuthStore) endGrant(_ context.Context, grantId string, endedBy string, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ended := s.ended[grantId]; !ended {
		s.ended[grantId] = endedBy
	}
	for hash, token := range s.tokens {
		if token.grantId == grantId {
			delete(s.tokens, hash)
		}
	}
	return nil
}

func (s *memoryOAuthStore) deleteExpired(_ context.Context, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for hash, token := range s.tokens {
		if token.expiresAt.Before(now) {
			delete(s.tokens, hash)
		}
	}
	return nil
}

// oauthFixture is the backend as an MCP client sees it: the authorization server, and /api/mcp behind the
// middleware in ModeEnforce.
type oauthFixture struct {
	t       *testing.T
	handler http.Handler
	store   oauthStore
	now     time.Time
}

func newOAuthFixture(t *testing.T, store oauthStore) *oauthFixture {
	t.Helper()
	p := newProviders(t)
	p.googleUsers[googleToken] = UserInfo{Email: janeEmail, VerifiedEmail: true}

	fixture := &oauthFixture{t: t, store: store, now: time.Now().Truncate(time.Second)}
	config := p.config(ModeEnforce)
	config.OAuthIssuer = testIssuer
	config.OAuthAuthorizeOrigin = testAuthorizeOrigin
	config.Now = func() time.Time { return fixture.now }

	authenticator := NewAuthenticator(config)
	server := newOAuthServer(authenticator, store)
	router := chi.NewRouter()
	router.Use(Middleware(authenticator, IsOAuthPath))
	server.Register(router)
	router.Post(mcpPath, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	fixture.handler = router
	return fixture
}

func (f *oauthFixture) do(request *http.Request) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, request)
	return recorder
}

func (f *oauthFixture) postForm(path string, form url.Values, headers ...string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for i := 0; i+1 < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	return f.do(request)
}

func (f *oauthFixture) callMcp(accessToken string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, mcpPath, http.NoBody)
	if accessToken != "" {
		request.Header.Set("Authorization", "Bearer "+accessToken)
	}
	return f.do(request)
}

func (f *oauthFixture) registerClient(redirectURIs ...string) string {
	f.t.Helper()
	body, err := json.Marshal(map[string]any{"client_name": "Test agent", "redirect_uris": redirectURIs})
	require.NoError(f.t, err)
	request := httptest.NewRequest(http.MethodPost, oauthRegisterPath, strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	recorder := f.do(request)
	require.Equal(f.t, http.StatusCreated, recorder.Code, recorder.Body.String())

	var registered struct {
		ClientId string `json:"client_id"`
	}
	require.NoError(f.t, json.Unmarshal(recorder.Body.Bytes(), &registered))
	require.NotEmpty(f.t, registered.ClientId)
	return registered.ClientId
}

func authorizeForm(clientId string, redirectURI string) url.Values {
	return url.Values{
		"response_type":         {"code"},
		"client_id":             {clientId},
		"redirect_uri":          {redirectURI},
		"state":                 {"state-of-the-client"},
		"code_challenge":        {hashCredential(testVerifier)},
		"code_challenge_method": {codeChallengeMethod},
	}
}

// allow posts the consent form as the signed-in person and returns the redirect back to the client.
func (f *oauthFixture) allow(clientId string) *url.URL {
	f.t.Helper()
	form := authorizeForm(clientId, testRedirectURI)
	form.Set("decision", "allow")
	recorder := f.postForm(oauthAuthorizePath, form, "Origin", testAuthorizeOrigin, accessTokenHeader, googleToken)
	require.Equal(f.t, http.StatusFound, recorder.Code, recorder.Body.String())
	target, err := url.Parse(recorder.Header().Get("Location"))
	require.NoError(f.t, err)
	return target
}

type tokenAnswer struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	Error        string `json:"error"`
}

func (f *oauthFixture) tokenRequest(form url.Values) (int, tokenAnswer) {
	f.t.Helper()
	recorder := f.postForm(oauthTokenPath, form)
	var answer tokenAnswer
	require.NoError(f.t, json.Unmarshal(recorder.Body.Bytes(), &answer), recorder.Body.String())
	return recorder.Code, answer
}

func exchangeForm(clientId string, code string) url.Values {
	return url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {clientId},
		"redirect_uri":  {testRedirectURI},
		"code_verifier": {testVerifier},
	}
}

func refreshForm(clientId string, refreshToken string) url.Values {
	return url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}, "client_id": {clientId}}
}

// signIn runs the whole flow and returns the client and its first pair of tokens.
func (f *oauthFixture) signIn() (string, tokenAnswer) {
	f.t.Helper()
	clientId := f.registerClient(testRedirectURI)
	code := f.allow(clientId).Query().Get("code")
	status, tokens := f.tokenRequest(exchangeForm(clientId, code))
	require.Equal(f.t, http.StatusOK, status)
	return clientId, tokens
}

func TestMcpClientIsToldWhereToSignIn(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t, newMemoryOAuthStore())

	recorder := f.callMcp("")
	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
	assert.Equal(t, `Bearer resource_metadata="`+testIssuer+`/.well-known/oauth-protected-resource"`, recorder.Header().Get("WWW-Authenticate"))

	for _, path := range []string{protectedResourceMetadataPath, protectedResourceMetadataPath + mcpPath} {
		recorder = f.do(httptest.NewRequest(http.MethodGet, path, http.NoBody))
		require.Equal(t, http.StatusOK, recorder.Code, path)
		var resource struct {
			Resource             string   `json:"resource"`
			AuthorizationServers []string `json:"authorization_servers"`
		}
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &resource))
		assert.Equal(t, testIssuer+mcpPath, resource.Resource)
		assert.Equal(t, []string{testIssuer}, resource.AuthorizationServers)
	}

	recorder = f.do(httptest.NewRequest(http.MethodGet, authorizationServerMetadataPath, http.NoBody))
	require.Equal(t, http.StatusOK, recorder.Code)
	var metadata map[string]any
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &metadata))
	assert.Equal(t, testIssuer, metadata["issuer"])
	// the page a person opens is on the host that signs them in, everything a client calls is on the other
	assert.Equal(t, testAuthorizeOrigin+oauthAuthorizePath, metadata["authorization_endpoint"])
	assert.Equal(t, testIssuer+oauthTokenPath, metadata["token_endpoint"])
	assert.Equal(t, testIssuer+oauthRegisterPath, metadata["registration_endpoint"])
	assert.Equal(t, []any{codeChallengeMethod}, metadata["code_challenge_methods_supported"])
}

func TestSignInFlow(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t, newMemoryOAuthStore())
	clientId := f.registerClient(testRedirectURI)

	// the page names the client and the person, and issues nothing
	page := f.do(func() *http.Request {
		request := httptest.NewRequest(http.MethodGet, oauthAuthorizePath+"?"+authorizeForm(clientId, testRedirectURI).Encode(), http.NoBody)
		request.Header.Set(accessTokenHeader, googleToken)
		return request
	}())
	require.Equal(t, http.StatusOK, page.Code)
	assert.Contains(t, page.Body.String(), "Test agent")
	assert.Contains(t, page.Body.String(), janeEmail)
	assert.Contains(t, page.Body.String(), "agent.example.test")
	assert.Contains(t, page.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'")
	assert.Contains(t, page.Header().Get("Content-Security-Policy"), "form-action 'self' https://agent.example.test")

	target := f.allow(clientId)
	assert.Equal(t, "agent.example.test", target.Host)
	assert.Equal(t, "state-of-the-client", target.Query().Get("state"))
	assert.Equal(t, testIssuer, target.Query().Get("iss"))
	code := target.Query().Get("code")
	require.NotEmpty(t, code)

	status, tokens := f.tokenRequest(exchangeForm(clientId, code))
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, "Bearer", tokens.TokenType)
	assert.Equal(t, 3600, tokens.ExpiresIn)
	assert.True(t, strings.HasPrefix(tokens.AccessToken, accessTokenPrefix))

	assert.Equal(t, http.StatusOK, f.callMcp(tokens.AccessToken).Code)

	refused := f.callMcp(accessTokenPrefix + "made-up")
	assert.Equal(t, http.StatusUnauthorized, refused.Code)
	assert.Contains(t, refused.Header().Get("WWW-Authenticate"), `error="invalid_token"`)

	// the access token ends after an hour, and the refresh token buys the next one
	f.now = f.now.Add(accessTokenTTL + time.Second)
	assert.Equal(t, http.StatusUnauthorized, f.callMcp(tokens.AccessToken).Code)

	status, next := f.tokenRequest(refreshForm(clientId, tokens.RefreshToken))
	require.Equal(t, http.StatusOK, status)
	assert.NotEqual(t, tokens.RefreshToken, next.RefreshToken)
	assert.Equal(t, http.StatusOK, f.callMcp(next.AccessToken).Code)
}

func TestLoopbackClientIsConnectedWithoutConsent(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t, newMemoryOAuthStore())
	clientId := f.registerClient(loopbackRedirectURI)

	get := func(headers ...string) *httptest.ResponseRecorder {
		// another port than the registered one: the client listens on whatever is free
		form := authorizeForm(clientId, "http://localhost:40001/callback")
		request := httptest.NewRequest(http.MethodGet, oauthAuthorizePath+"?"+form.Encode(), http.NoBody)
		for i := 0; i+1 < len(headers); i += 2 {
			request.Header.Set(headers[i], headers[i+1])
		}
		return f.do(request)
	}

	// still only for a person who is signed in
	assert.Equal(t, http.StatusUnauthorized, get().Code)

	recorder := get(accessTokenHeader, googleToken)
	require.Equal(t, http.StatusFound, recorder.Code, recorder.Body.String())
	target, err := url.Parse(recorder.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, "localhost:40001", target.Host)
	assert.Equal(t, "state-of-the-client", target.Query().Get("state"))

	form := exchangeForm(clientId, target.Query().Get("code"))
	form.Set("redirect_uri", "http://localhost:40001/callback")
	status, tokens := f.tokenRequest(form)
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, http.StatusOK, f.callMcp(tokens.AccessToken).Code)
}

func TestLocalUserStandsForTheProxyOnThisMachineOnly(t *testing.T) {
	t.Parallel()
	p := newProviders(t)
	config := p.config(ModeEnforce)
	config.OAuthIssuer = testIssuer
	config.OAuthAuthorizeOrigin = testAuthorizeOrigin
	config.OAuthLocalUser = janeEmail
	authenticator := NewAuthenticator(config)
	server := newOAuthServer(authenticator, newMemoryOAuthStore())
	router := chi.NewRouter()
	router.Use(Middleware(authenticator, IsOAuthPath))
	server.Register(router)
	router.Post(mcpPath, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	require.NoError(t, server.store.registerClient(t.Context(), oauthClient{id: "client", name: "Test agent", redirectURIs: []string{loopbackRedirectURI}}, time.Now()))
	authorize := func(remoteAddr string, headers ...string) int {
		request := httptest.NewRequest(http.MethodGet, oauthAuthorizePath+"?"+authorizeForm("client", loopbackRedirectURI).Encode(), http.NoBody)
		request.RemoteAddr = remoteAddr
		for i := 0; i+1 < len(headers); i += 2 {
			request.Header.Set(headers[i], headers[i+1])
		}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		return recorder.Code
	}

	assert.Equal(t, http.StatusFound, authorize("127.0.0.1:50000"))
	assert.Equal(t, http.StatusFound, authorize("[::1]:50000"))
	assert.Equal(t, http.StatusUnauthorized, authorize("10.0.0.7:50000"))
	// a proxy on this machine forwards somebody else
	assert.Equal(t, http.StatusUnauthorized, authorize("127.0.0.1:50000", "X-Forwarded-For", "10.0.0.7"))

	// it signs nobody in on the API itself, or a local agent would never be asked to sign in
	request := httptest.NewRequest(http.MethodPost, mcpPath, http.NoBody)
	request.RemoteAddr = "127.0.0.1:50000"
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	assert.Equal(t, http.StatusUnauthorized, recorder.Code)
}

func TestAuthorizeRefuses(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t, newMemoryOAuthStore())
	clientId := f.registerClient(testRedirectURI)

	get := func(form url.Values, headers ...string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, oauthAuthorizePath+"?"+form.Encode(), http.NoBody)
		for i := 0; i+1 < len(headers); i += 2 {
			request.Header.Set(headers[i], headers[i+1])
		}
		return f.do(request)
	}

	t.Run("a person who is not signed in", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, http.StatusUnauthorized, get(authorizeForm(clientId, testRedirectURI)).Code)
	})
	t.Run("a bearer token in place of the Google sign-in", func(t *testing.T) {
		t.Parallel()
		recorder := get(authorizeForm(clientId, testRedirectURI), "Authorization", "Bearer "+serviceToken(t, goodSpaceSecret))
		assert.Equal(t, http.StatusUnauthorized, recorder.Code)
	})
	t.Run("an unknown client, on the page and not by a redirect", func(t *testing.T) {
		t.Parallel()
		recorder := get(authorizeForm("ijperf_client_unknown", testRedirectURI), accessTokenHeader, googleToken)
		assert.Equal(t, http.StatusBadRequest, recorder.Code)
		assert.Empty(t, recorder.Header().Get("Location"))
	})
	t.Run("a redirect URI that was not registered, on the page and not by a redirect", func(t *testing.T) {
		t.Parallel()
		recorder := get(authorizeForm(clientId, "https://attacker.example/callback"), accessTokenHeader, googleToken)
		assert.Equal(t, http.StatusBadRequest, recorder.Code)
		assert.Empty(t, recorder.Header().Get("Location"))
	})
	t.Run("no PKCE challenge", func(t *testing.T) {
		t.Parallel()
		form := authorizeForm(clientId, testRedirectURI)
		form.Del("code_challenge")
		recorder := get(form, accessTokenHeader, googleToken)
		require.Equal(t, http.StatusFound, recorder.Code)
		assert.Contains(t, recorder.Header().Get("Location"), "error=invalid_request")
	})
	t.Run("the plain PKCE method", func(t *testing.T) {
		t.Parallel()
		form := authorizeForm(clientId, testRedirectURI)
		form.Set("code_challenge_method", "plain")
		recorder := get(form, accessTokenHeader, googleToken)
		require.Equal(t, http.StatusFound, recorder.Code)
		assert.Contains(t, recorder.Header().Get("Location"), "error=invalid_request")
	})
	t.Run("a form posted from another site", func(t *testing.T) {
		t.Parallel()
		form := authorizeForm(clientId, testRedirectURI)
		form.Set("decision", "allow")
		recorder := f.postForm(oauthAuthorizePath, form, "Origin", "https://attacker.example", accessTokenHeader, googleToken)
		assert.Equal(t, http.StatusForbidden, recorder.Code)
		assert.Empty(t, recorder.Header().Get("Location"))
	})
	t.Run("a person who pressed Cancel", func(t *testing.T) {
		t.Parallel()
		form := authorizeForm(clientId, testRedirectURI)
		form.Set("decision", "deny")
		recorder := f.postForm(oauthAuthorizePath, form, "Origin", testAuthorizeOrigin, accessTokenHeader, googleToken)
		require.Equal(t, http.StatusFound, recorder.Code)
		assert.Contains(t, recorder.Header().Get("Location"), "error=access_denied")
		assert.NotContains(t, recorder.Header().Get("Location"), "code=")
	})
}

func TestCodeExchangeRefuses(t *testing.T) {
	t.Parallel()

	cases := map[string]func(form url.Values){
		"a wrong verifier":           func(form url.Values) { form.Set("code_verifier", "not-the-verifier") },
		"no verifier":                func(form url.Values) { form.Del("code_verifier") },
		"another client":             func(form url.Values) { form.Set("client_id", "ijperf_client_other") },
		"another redirect URI":       func(form url.Values) { form.Set("redirect_uri", "http://localhost:1/other") },
		"a code that was not issued": func(form url.Values) { form.Set("code", codePrefix+"made-up") },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newOAuthFixture(t, newMemoryOAuthStore())
			clientId := f.registerClient(testRedirectURI)
			code := f.allow(clientId).Query().Get("code")

			form := exchangeForm(clientId, code)
			change(form)
			status, answer := f.tokenRequest(form)
			assert.Equal(t, http.StatusBadRequest, status)
			assert.Equal(t, "invalid_grant", answer.Error)
			assert.Empty(t, answer.AccessToken)
		})
	}

	t.Run("an expired code", func(t *testing.T) {
		t.Parallel()
		f := newOAuthFixture(t, newMemoryOAuthStore())
		clientId := f.registerClient(testRedirectURI)
		code := f.allow(clientId).Query().Get("code")

		f.now = f.now.Add(codeTTL + time.Second)
		status, answer := f.tokenRequest(exchangeForm(clientId, code))
		assert.Equal(t, http.StatusBadRequest, status)
		assert.Equal(t, "invalid_grant", answer.Error)
	})
}

func TestCodePresentedTwiceEndsTheConnection(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t, newMemoryOAuthStore())
	clientId := f.registerClient(testRedirectURI)
	code := f.allow(clientId).Query().Get("code")

	status, tokens := f.tokenRequest(exchangeForm(clientId, code))
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, http.StatusOK, f.callMcp(tokens.AccessToken).Code)

	status, answer := f.tokenRequest(exchangeForm(clientId, code))
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_grant", answer.Error)

	// two parties hold the code, so what its first use handed out stops working
	assert.Equal(t, http.StatusUnauthorized, f.callMcp(tokens.AccessToken).Code)
	status, _ = f.tokenRequest(refreshForm(clientId, tokens.RefreshToken))
	assert.Equal(t, http.StatusBadRequest, status)
}

func TestRefreshTokenPresentedTwice(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t, newMemoryOAuthStore())
	clientId, first := f.signIn()

	status, second := f.tokenRequest(refreshForm(clientId, first.RefreshToken))
	require.Equal(t, http.StatusOK, status)

	// at once: a second process of the client that lost the race. It is refused and the connection stays.
	status, answer := f.tokenRequest(refreshForm(clientId, first.RefreshToken))
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_grant", answer.Error)
	assert.Equal(t, http.StatusOK, f.callMcp(second.AccessToken).Code)

	// later: two parties hold the token, and the whole connection ends
	f.now = f.now.Add(refreshRaceWindow + time.Second)
	status, _ = f.tokenRequest(refreshForm(clientId, first.RefreshToken))
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, http.StatusUnauthorized, f.callMcp(second.AccessToken).Code)
	status, _ = f.tokenRequest(refreshForm(clientId, second.RefreshToken))
	assert.Equal(t, http.StatusBadRequest, status)
}

// connectionEndsAfterItsLifetime refreshes a connection every 5 days: that keeps it until 14 days after the sign-in
// and no longer.
func connectionEndsAfterItsLifetime(t *testing.T, f *oauthFixture) {
	t.Helper()
	clientId, tokens := f.signIn()
	signedInAt := f.now

	for range 2 {
		f.now = f.now.Add(5 * 24 * time.Hour)
		status, next := f.tokenRequest(refreshForm(clientId, tokens.RefreshToken))
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, 3600, next.ExpiresIn)
		tokens = next
	}

	// half an hour before the end the access token gets what is left of the connection, not its usual hour
	f.now = signedInAt.Add(grantLifetime - 30*time.Minute)
	status, last := f.tokenRequest(refreshForm(clientId, tokens.RefreshToken))
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, 1800, last.ExpiresIn)
	assert.Equal(t, http.StatusOK, f.callMcp(last.AccessToken).Code)

	f.now = signedInAt.Add(grantLifetime + time.Second)
	assert.Equal(t, http.StatusUnauthorized, f.callMcp(last.AccessToken).Code)
	status, answer := f.tokenRequest(refreshForm(clientId, last.RefreshToken))
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_grant", answer.Error)

	// the person signs in again and gets a connection with a life of its own
	_, again := f.signIn()
	assert.Equal(t, 3600, again.ExpiresIn)
	assert.Equal(t, http.StatusOK, f.callMcp(again.AccessToken).Code)
}

func TestConnectionEndsAfterItsLifetime(t *testing.T) {
	t.Parallel()
	connectionEndsAfterItsLifetime(t, newOAuthFixture(t, newMemoryOAuthStore()))
}

func TestRefreshTokenOfAnotherClientIsRefused(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t, newMemoryOAuthStore())
	clientId, tokens := f.signIn()

	status, _ := f.tokenRequest(refreshForm("ijperf_client_other", tokens.RefreshToken))
	assert.Equal(t, http.StatusBadRequest, status)

	// and it is not spent by that
	status, _ = f.tokenRequest(refreshForm(clientId, tokens.RefreshToken))
	assert.Equal(t, http.StatusOK, status)
}

func TestRevokeEndsTheConnection(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t, newMemoryOAuthStore())
	clientId, tokens := f.signIn()

	// a token of another client, or one that does not exist, changes nothing and still answers 200
	assert.Equal(t, http.StatusOK, f.postForm(oauthRevokePath, url.Values{"token": {tokens.RefreshToken}, "client_id": {"ijperf_client_other"}}).Code)
	assert.Equal(t, http.StatusOK, f.postForm(oauthRevokePath, url.Values{"token": {"made-up"}, "client_id": {clientId}}).Code)
	assert.Equal(t, http.StatusOK, f.callMcp(tokens.AccessToken).Code)

	assert.Equal(t, http.StatusOK, f.postForm(oauthRevokePath, url.Values{"token": {tokens.RefreshToken}, "client_id": {clientId}}).Code)
	assert.Equal(t, http.StatusUnauthorized, f.callMcp(tokens.AccessToken).Code)
	status, _ := f.tokenRequest(refreshForm(clientId, tokens.RefreshToken))
	assert.Equal(t, http.StatusBadRequest, status)
}

func TestRegistrationChecksRedirectURIs(t *testing.T) {
	t.Parallel()
	f := newOAuthFixture(t, newMemoryOAuthStore())

	register := func(redirectURIs ...string) int {
		body, err := json.Marshal(map[string]any{"redirect_uris": redirectURIs})
		require.NoError(t, err)
		request := httptest.NewRequest(http.MethodPost, oauthRegisterPath, strings.NewReader(string(body)))
		request.Header.Set("Content-Type", "application/json")
		return f.do(request).Code
	}

	for _, allowed := range []string{
		"http://localhost:1234/callback",
		"http://127.0.0.1/callback",
		"http://[::1]:8080/cb",
		"https://vscode.dev/redirect",
		"cursor://anysphere.cursor-mcp/oauth/callback",
		"com.example.app:/oauth",
	} {
		assert.Equal(t, http.StatusCreated, register(allowed), allowed)
	}
	for _, refused := range []string{
		"http://example.com/callback",
		"http://localhost.example.com/callback",
		"https://example.com/callback#fragment",
		"javascript:alert(1)",
		"data:text/html,hello",
		"/relative",
		"",
	} {
		assert.Equal(t, http.StatusBadRequest, register(refused), refused)
	}
	assert.Equal(t, http.StatusBadRequest, register())
}

func TestLoopbackRedirectMayUseAnotherPort(t *testing.T) {
	t.Parallel()
	registered := []string{"http://localhost:1000/callback", "https://vscode.dev/redirect"}

	assert.True(t, matchesRedirectURI(registered, "http://localhost:1000/callback"))
	assert.True(t, matchesRedirectURI(registered, "http://localhost:2000/callback"))
	assert.True(t, matchesRedirectURI(registered, "https://vscode.dev/redirect"))

	assert.False(t, matchesRedirectURI(registered, "http://localhost:2000/other"))
	assert.False(t, matchesRedirectURI(registered, "http://127.0.0.1:1000/callback"))
	assert.False(t, matchesRedirectURI(registered, "http://localhost.example.com:1000/callback"))
	assert.False(t, matchesRedirectURI(registered, "https://vscode.dev:444/redirect"))
	assert.False(t, matchesRedirectURI(registered, "https://vscode.dev/redirect/other"))
}

func TestEnforcedPathAnswers401InLogMode(t *testing.T) {
	t.Parallel()
	p := newProviders(t)
	config := p.config(ModeLog)
	config.EnforcedPaths = []string{mcpPath}

	status, reached := call(t, config, mcpPath)
	assert.Equal(t, http.StatusUnauthorized, status)
	assert.False(t, reached)

	status, reached = call(t, config, "/api/mcpother")
	assert.Equal(t, http.StatusOK, status)
	assert.True(t, reached)

	status, reached = call(t, config, "/api/q/payload")
	assert.Equal(t, http.StatusOK, status)
	assert.True(t, reached)
}

// TestPostgresOAuthStore runs the flows that depend on what the store does against a database that has the tables
// of db-schema/meta/mcp_oauth.sql. It is skipped unless OAUTH_TEST_DATABASE_URL names one.
func TestPostgresOAuthStore(t *testing.T) {
	t.Parallel()
	databaseURL := os.Getenv("OAUTH_TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("OAUTH_TEST_DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(t.Context(), databaseURL)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	store := &postgresOAuthStore{pool: pool}

	// sign in, refresh and revoke
	{
		f := newOAuthFixture(t, store)
		clientId, first := f.signIn()
		require.Equal(t, http.StatusOK, f.callMcp(first.AccessToken).Code)

		client, err := store.client(t.Context(), clientId)
		require.NoError(t, err)
		require.NotNil(t, client)
		assert.Equal(t, "Test agent", client.name)
		assert.True(t, slices.Equal([]string{testRedirectURI}, client.redirectURIs))

		status, second := f.tokenRequest(refreshForm(clientId, first.RefreshToken))
		require.Equal(t, http.StatusOK, status)
		assert.Equal(t, http.StatusOK, f.callMcp(second.AccessToken).Code)

		status, _ = f.tokenRequest(refreshForm(clientId, first.RefreshToken))
		assert.Equal(t, http.StatusBadRequest, status)
		assert.Equal(t, http.StatusOK, f.callMcp(second.AccessToken).Code, "a lost race must not end the connection")

		assert.Equal(t, http.StatusOK, f.postForm(oauthRevokePath, url.Values{"token": {second.AccessToken}, "client_id": {clientId}}).Code)
		assert.Equal(t, http.StatusUnauthorized, f.callMcp(second.AccessToken).Code)
		status, _ = f.tokenRequest(refreshForm(clientId, second.RefreshToken))
		assert.Equal(t, http.StatusBadRequest, status)
	}

	// a refresh token presented twice
	{
		f := newOAuthFixture(t, store)
		clientId, first := f.signIn()
		status, second := f.tokenRequest(refreshForm(clientId, first.RefreshToken))
		require.Equal(t, http.StatusOK, status)

		f.now = f.now.Add(refreshRaceWindow + time.Second)
		status, _ = f.tokenRequest(refreshForm(clientId, first.RefreshToken))
		assert.Equal(t, http.StatusBadRequest, status)
		assert.Equal(t, http.StatusUnauthorized, f.callMcp(second.AccessToken).Code)
		status, _ = f.tokenRequest(refreshForm(clientId, second.RefreshToken))
		assert.Equal(t, http.StatusBadRequest, status)
	}

	// a code presented twice
	{
		f := newOAuthFixture(t, store)
		clientId := f.registerClient(testRedirectURI)
		code := f.allow(clientId).Query().Get("code")
		status, tokens := f.tokenRequest(exchangeForm(clientId, code))
		require.Equal(t, http.StatusOK, status)

		status, _ = f.tokenRequest(exchangeForm(clientId, code))
		assert.Equal(t, http.StatusBadRequest, status)
		assert.Equal(t, http.StatusUnauthorized, f.callMcp(tokens.AccessToken).Code)
	}

	// a connection ends 14 days after its sign-in
	connectionEndsAfterItsLifetime(t, newOAuthFixture(t, store))

	// expired credentials and unused clients are dropped
	{
		f := newOAuthFixture(t, store)
		unused := f.registerClient(testRedirectURI)
		clientId, tokens := f.signIn()

		require.NoError(t, store.deleteExpired(t.Context(), f.now.Add(unusedClientTTL+refreshTokenTTL)))

		client, err := store.client(t.Context(), unused)
		require.NoError(t, err)
		assert.Nil(t, client)
		client, err = store.client(t.Context(), clientId)
		require.NoError(t, err)
		assert.NotNil(t, client, "a client somebody consented to stays")
		grantId, _, err := store.grantOf(t.Context(), hashCredential(tokens.RefreshToken))
		require.NoError(t, err)
		assert.Empty(t, grantId)
	}
}
