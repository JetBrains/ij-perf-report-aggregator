package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	protectedResourceMetadataPath   = "/.well-known/oauth-protected-resource"
	authorizationServerMetadataPath = "/.well-known/oauth-authorization-server"
	oauthPathPrefix                 = "/api/oauth/"
	oauthAuthorizePath              = oauthPathPrefix + "authorize"
	oauthTokenPath                  = oauthPathPrefix + "token"
	oauthRegisterPath               = oauthPathPrefix + "register"
	oauthRevokePath                 = oauthPathPrefix + "revoke"
	mcpPath                         = "/api/mcp"

	oauthScope          = "mcp"
	codeChallengeMethod = "S256"

	// the prefix lets a bearer token be recognized without a lookup
	accessTokenPrefix  = "ijperf_at_"
	refreshTokenPrefix = "ijperf_rt_"
	codePrefix         = "ijperf_code_"
	clientIdPrefix     = "ijperf_client_"

	codeTTL         = time.Minute
	accessTokenTTL  = time.Hour
	refreshTokenTTL = 30 * 24 * time.Hour

	maxRedirectURIs    = 10
	maxRedirectURISize = 2000
	maxClientNameSize  = 200
	maxOAuthBodySize   = 64 << 10

	endedByClient       = "client"
	endedByCodeReuse    = "code_reuse"
	endedByRefreshReuse = "refresh_reuse"
)

// IsOAuthPath tells the paths of the authorization server. They take no credential: a client that has not signed
// in yet reads the metadata, registers and exchanges its code, and the authorize page checks the person by itself.
func IsOAuthPath(path string) bool {
	return strings.HasPrefix(path, oauthPathPrefix) || strings.HasPrefix(path, "/.well-known/oauth-")
}

// OAuthServer is the OAuth 2.1 authorization server that MCP clients sign in through (AT-5867): a client finds it
// from the 401 of /api/mcp, registers itself, opens the authorize page in a browser once and then refreshes its
// token by itself, until the connection is 14 days old (grantLifetime) and the person has to sign in again.
//
// The server has no login of its own. The authorize page is opened on the dashboard host, where oauth2-proxy signs
// the person in with Google before the request comes here; everything else is on the API host, which has no proxy,
// because a client that is answered with a login redirect cannot go on.
type OAuthServer struct {
	// issuer is the origin of the API host and authorizeOrigin the origin of the dashboard host
	issuer          string
	authorizeOrigin string
	store           oauthStore
	authenticator   *Authenticator
	now             func() time.Time
}

// NewOAuthServer keeps the grants in the meta database and makes the authenticator accept the tokens it issues.
func NewOAuthServer(authenticator *Authenticator, pool *pgxpool.Pool) *OAuthServer {
	return newOAuthServer(authenticator, &postgresOAuthStore{pool: pool})
}

func newOAuthServer(authenticator *Authenticator, store oauthStore) *OAuthServer {
	authenticator.oauth = store
	return &OAuthServer{
		issuer:          authenticator.config.OAuthIssuer,
		authorizeOrigin: authenticator.config.OAuthAuthorizeOrigin,
		store:           store,
		authenticator:   authenticator,
		now:             authenticator.config.Now,
	}
}

func (s *OAuthServer) Register(router chi.Router) {
	if localUser := s.authenticator.config.OAuthLocalUser; localUser != "" {
		slog.Warn("MCP sign-in takes every browser on this machine as " + localUser + "; this is for a local run only")
	}
	// RFC 9728 and RFC 8414: a client that derives the address of a document and does not read it from the 401
	// inserts the path of the resource, so each document answers with and without it
	router.Get(protectedResourceMetadataPath, s.protectedResourceMetadata)
	router.Get(protectedResourceMetadataPath+"/*", s.protectedResourceMetadata)
	router.Get(authorizationServerMetadataPath, s.authorizationServerMetadata)
	router.Get(authorizationServerMetadataPath+"/*", s.authorizationServerMetadata)

	router.Post(oauthRegisterPath, s.register)
	router.Get(oauthAuthorizePath, s.authorizePage)
	router.Post(oauthAuthorizePath, s.authorizeDecision)
	router.Post(oauthTokenPath, s.token)
	router.Post(oauthRevokePath, s.revoke)
}

func (s *OAuthServer) protectedResourceMetadata(writer http.ResponseWriter, _ *http.Request) {
	writeOAuthJSON(writer, http.StatusOK, map[string]any{
		"resource":                 s.issuer + mcpPath,
		"authorization_servers":    []string{s.issuer},
		"bearer_methods_supported": []string{"header"},
		"scopes_supported":         []string{oauthScope},
	})
}

func (s *OAuthServer) authorizationServerMetadata(writer http.ResponseWriter, _ *http.Request) {
	writeOAuthJSON(writer, http.StatusOK, map[string]any{
		"issuer":                   s.issuer,
		"authorization_endpoint":   s.authorizeOrigin + oauthAuthorizePath,
		"token_endpoint":           s.issuer + oauthTokenPath,
		"registration_endpoint":    s.issuer + oauthRegisterPath,
		"revocation_endpoint":      s.issuer + oauthRevokePath,
		"response_types_supported": []string{"code"},
		"grant_types_supported":    []string{"authorization_code", "refresh_token"},
		// S256 only: with `plain` the challenge is its own verifier, which proves nothing
		"code_challenge_methods_supported":               []string{codeChallengeMethod},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"revocation_endpoint_auth_methods_supported":     []string{"none"},
		"scopes_supported":                               []string{oauthScope},
		"authorization_response_iss_parameter_supported": true,
	})
}

// register is RFC 7591. It is open, because a client cannot authenticate before it has credentials, and a
// registration grants nothing: a person still has to allow the client on the authorize page.
func (s *OAuthServer) register(writer http.ResponseWriter, request *http.Request) {
	var body struct {
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
	}
	if err := json.NewDecoder(io.LimitReader(request.Body, maxOAuthBodySize)).Decode(&body); err != nil {
		writeOAuthError(writer, http.StatusBadRequest, "invalid_client_metadata", "the body is not JSON")
		return
	}

	name := strings.TrimSpace(body.ClientName)
	if name == "" {
		name = "MCP client"
	}
	switch {
	case len(name) > maxClientNameSize:
		writeOAuthError(writer, http.StatusBadRequest, "invalid_client_metadata", "client_name is too long")
		return
	case len(body.RedirectURIs) == 0 || len(body.RedirectURIs) > maxRedirectURIs:
		writeOAuthError(writer, http.StatusBadRequest, "invalid_redirect_uri", "redirect_uris must have 1 to 10 entries")
		return
	}
	for _, redirectURI := range body.RedirectURIs {
		if !isAllowedRedirectURI(redirectURI) {
			writeOAuthError(writer, http.StatusBadRequest, "invalid_redirect_uri",
				"a redirect URI must be http on loopback, https or a private-use scheme, without a fragment")
			return
		}
	}

	now := s.now()
	client := oauthClient{id: newCredential(clientIdPrefix), name: name, redirectURIs: body.RedirectURIs}
	if err := s.store.registerClient(request.Context(), client, now); err != nil {
		s.storeFailed(writer, "register a client", err)
		return
	}

	writeOAuthJSON(writer, http.StatusCreated, map[string]any{
		"client_id":                  client.id,
		"client_id_issued_at":        now.Unix(),
		"client_name":                client.name,
		"redirect_uris":              client.redirectURIs,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	})
}

// authorizeRequest is what a client sends to the authorize page, and what the form of the page sends back.
type authorizeRequest struct {
	clientId      string
	redirectURI   string
	state         string
	codeChallenge string
}

// readAuthorizeRequest answers a wrong client or redirect URI on the page and never by a redirect: a redirect to a
// target that is not checked is an open redirect. Other faults go back to the client, which is known by then.
func (s *OAuthServer) readAuthorizeRequest(writer http.ResponseWriter, request *http.Request) (*authorizeRequest, *oauthClient) {
	if err := request.ParseForm(); err != nil {
		writeErrorPage(writer, http.StatusBadRequest, "The request cannot be read.")
		return nil, nil
	}
	form := request.Form
	authorize := &authorizeRequest{
		clientId:      form.Get("client_id"),
		redirectURI:   form.Get("redirect_uri"),
		state:         form.Get("state"),
		codeChallenge: form.Get("code_challenge"),
	}

	client, err := s.store.client(request.Context(), authorize.clientId)
	switch {
	case err != nil:
		slog.Error("MCP sign-in: cannot read a client", "error", err)
		writeErrorPage(writer, http.StatusServiceUnavailable, "IJ Perf cannot reach its database. Try again in a minute.")
		return nil, nil
	case client == nil:
		writeErrorPage(writer, http.StatusBadRequest, "This client is not registered. Remove the IJ Perf MCP server from your agent and add it again.")
		return nil, nil
	case !matchesRedirectURI(client.redirectURIs, authorize.redirectURI):
		writeErrorPage(writer, http.StatusBadRequest, "The client asks to be sent to an address it did not register.")
		return nil, nil
	}

	switch {
	case form.Get("response_type") != "code":
		s.redirectError(writer, request, authorize, "unsupported_response_type", "response_type must be code")
		return nil, nil
	case authorize.codeChallenge == "" || form.Get("code_challenge_method") != codeChallengeMethod:
		s.redirectError(writer, request, authorize, "invalid_request", "a code_challenge with the method S256 is required")
		return nil, nil
	}
	return authorize, client
}

// person is who the browser is signed in as. Only the Google sign-in of the dashboard host counts here: a bearer
// token would let a connection start another one.
func (s *OAuthServer) person(writer http.ResponseWriter, request *http.Request) (string, bool) {
	if localUser := s.authenticator.config.OAuthLocalUser; localUser != "" && isFromThisMachine(request) {
		return localUser, true
	}
	identity, err := s.authenticator.googleIdentity(request)
	switch {
	case err == nil:
		return identity.Name, true
	case isUnavailable(err):
		writeErrorPage(writer, http.StatusServiceUnavailable, "IJ Perf cannot check your sign-in now. Try again in a minute.")
	default:
		slog.Warn("MCP sign-in refused", "reason", err.Error(), "host", request.Host)
		writeErrorPage(writer, http.StatusUnauthorized,
			"You are not signed in to IJ Perf with a JetBrains Google account. Open this page from "+s.authorizeOrigin+".")
	}
	return "", false
}

// authorizePage shows who asks for what and issues nothing: being signed in is not consent. Registration is open,
// so without the page a link would be enough to connect a signed-in person to a client of somebody else.
//
// A client that returns to a loopback address is connected without the page. Its code goes to the person's own
// machine, where nobody else receives it, and a program that listens there can read the agent's stored token
// anyway. This is what Claude Code and Codex do, so their sign-in takes no click.
func (s *OAuthServer) authorizePage(writer http.ResponseWriter, request *http.Request) {
	authorize, client := s.readAuthorizeRequest(writer, request)
	if authorize == nil {
		return
	}
	email, ok := s.person(writer, request)
	if !ok {
		return
	}
	if isLoopbackRedirectURI(authorize.redirectURI) {
		s.allow(writer, request, authorize, email)
		return
	}
	writeConsentPage(writer, consentPage{
		ClientName:    client.name,
		Email:         email,
		RedirectHost:  redirectHostOf(authorize.redirectURI),
		Action:        oauthAuthorizePath,
		ClientId:      authorize.clientId,
		RedirectURI:   authorize.redirectURI,
		State:         authorize.state,
		CodeChallenge: authorize.codeChallenge,
		Method:        codeChallengeMethod,
	})
}

// authorizeDecision is the form of the authorize page. A form on another site posts with the person's sign-in as
// readily as a link arrives with it, so only a post from this page counts.
func (s *OAuthServer) authorizeDecision(writer http.ResponseWriter, request *http.Request) {
	if request.Header.Get("Origin") != s.authorizeOrigin {
		writeErrorPage(writer, http.StatusForbidden, "This request did not come from the IJ Perf sign-in page.")
		return
	}
	authorize, _ := s.readAuthorizeRequest(writer, request)
	if authorize == nil {
		return
	}
	email, ok := s.person(writer, request)
	if !ok {
		return
	}
	if request.PostForm.Get("decision") != "allow" {
		s.redirectError(writer, request, authorize, "access_denied", "the user did not allow the connection")
		return
	}
	s.allow(writer, request, authorize, email)
}

// allow issues a code for the person and sends the browser back to the client with it.
func (s *OAuthServer) allow(writer http.ResponseWriter, request *http.Request, authorize *authorizeRequest, email string) {
	code := newCredential(codePrefix)
	err := s.store.saveCode(request.Context(), authorizationCode{
		hash:          hashCredential(code),
		grantId:       newCredential("grant_"),
		clientId:      authorize.clientId,
		redirectURI:   authorize.redirectURI,
		codeChallenge: authorize.codeChallenge,
		email:         email,
		expiresAt:     s.now().Add(codeTTL),
	})
	if err != nil {
		slog.Error("MCP sign-in: cannot store a code", "error", err)
		writeErrorPage(writer, http.StatusServiceUnavailable, "IJ Perf cannot reach its database. Try again in a minute.")
		return
	}
	slog.Info("MCP sign-in allowed", "email", email, "client", authorize.clientId, "returnsTo", redirectHostOf(authorize.redirectURI))
	s.redirect(writer, request, authorize, url.Values{"code": {code}})
}

func (s *OAuthServer) redirectError(writer http.ResponseWriter, request *http.Request, authorize *authorizeRequest, code string, description string) {
	s.redirect(writer, request, authorize, url.Values{"error": {code}, "error_description": {description}})
}

// redirect sends the browser back to the client; the redirect URI was checked against the registration.
func (s *OAuthServer) redirect(writer http.ResponseWriter, request *http.Request, authorize *authorizeRequest, parameters url.Values) {
	target, err := url.Parse(authorize.redirectURI)
	if err != nil {
		writeErrorPage(writer, http.StatusBadRequest, "The address of the client cannot be read.")
		return
	}
	query := target.Query()
	maps.Copy(query, parameters)
	if authorize.state != "" {
		query.Set("state", authorize.state)
	}
	// RFC 9207: the client can tell which server answered
	query.Set("iss", s.issuer)
	target.RawQuery = query.Encode()

	writer.Header().Set("Cache-Control", "no-store")
	http.Redirect(writer, request, target.String(), http.StatusFound)
}

func (s *OAuthServer) token(writer http.ResponseWriter, request *http.Request) {
	request.Body = http.MaxBytesReader(writer, request.Body, maxOAuthBodySize)
	if err := request.ParseForm(); err != nil {
		writeOAuthError(writer, http.StatusBadRequest, "invalid_request", "the body is not a form")
		return
	}
	switch request.PostForm.Get("grant_type") {
	case "authorization_code":
		s.exchangeCode(writer, request)
	case "refresh_token":
		s.refresh(writer, request)
	default:
		writeOAuthError(writer, http.StatusBadRequest, "unsupported_grant_type", "grant_type must be authorization_code or refresh_token")
	}
}

func (s *OAuthServer) exchangeCode(writer http.ResponseWriter, request *http.Request) {
	ctx := request.Context()
	form := request.PostForm
	now := s.now()

	// the code is spent before it is checked, so that a wrong guess of the verifier cannot be repeated
	code, replayedGrantId, err := s.store.consumeCode(ctx, hashCredential(form.Get("code")), now)
	if err != nil {
		s.storeFailed(writer, "spend a code", err)
		return
	}
	if code == nil {
		if replayedGrantId != "" {
			// RFC 6749 4.1.2: a code that comes twice is held by two parties, so what the first use handed out ends
			slog.Warn("MCP sign-in: a code was presented twice, ending its grant", "grant", replayedGrantId)
			if err := s.store.endGrant(ctx, replayedGrantId, endedByCodeReuse, now); err != nil {
				slog.Error("MCP sign-in: cannot end a grant", "error", err)
			}
		}
		writeOAuthError(writer, http.StatusBadRequest, "invalid_grant", "the code is unknown, expired or already used")
		return
	}

	switch {
	case code.clientId != form.Get("client_id"):
		writeOAuthError(writer, http.StatusBadRequest, "invalid_grant", "the code was issued to another client")
	case code.redirectURI != form.Get("redirect_uri"):
		writeOAuthError(writer, http.StatusBadRequest, "invalid_grant", "redirect_uri is not the one the code was issued for")
	case !verifyCodeChallenge(form.Get("code_verifier"), code.codeChallenge):
		writeOAuthError(writer, http.StatusBadRequest, "invalid_grant", "code_verifier does not match the code_challenge")
	default:
		s.issue(writer, request, code.grantId, code.clientId, code.email)
	}
}

func (s *OAuthServer) refresh(writer http.ResponseWriter, request *http.Request) {
	ctx := request.Context()
	form := request.PostForm
	now := s.now()

	outcome, token, err := s.store.consumeRefreshToken(ctx, hashCredential(form.Get("refresh_token")), form.Get("client_id"), now)
	if err != nil {
		s.storeFailed(writer, "spend a refresh token", err)
		return
	}
	switch outcome {
	case refreshRotated:
		s.issue(writer, request, token.grantId, token.clientId, token.email)
	case refreshReplayed:
		slog.Warn("MCP sign-in: a refresh token was presented twice, ending its grant", "grant", token.grantId)
		if err := s.store.endGrant(ctx, token.grantId, endedByRefreshReuse, now); err != nil {
			slog.Error("MCP sign-in: cannot end a grant", "error", err)
		}
		writeOAuthError(writer, http.StatusBadRequest, "invalid_grant", "the refresh token was already used")
	case refreshRaced:
		writeOAuthError(writer, http.StatusBadRequest, "invalid_grant", "the refresh token was already used")
	default:
		writeOAuthError(writer, http.StatusBadRequest, "invalid_grant", "the refresh token is unknown or expired")
	}
}

func (s *OAuthServer) issue(writer http.ResponseWriter, request *http.Request, grantId string, clientId string, email string) {
	ctx := request.Context()
	now := s.now()
	accessToken := newCredential(accessTokenPrefix)
	refreshToken := newCredential(refreshTokenPrefix)

	access := issuedToken{hash: hashCredential(accessToken), kind: tokenKindAccess, grantId: grantId, clientId: clientId, email: email, expiresAt: now.Add(accessTokenTTL)}
	refresh := issuedToken{hash: hashCredential(refreshToken), kind: tokenKindRefresh, grantId: grantId, clientId: clientId, email: email, expiresAt: now.Add(refreshTokenTTL)}
	// the store shortens both lives to the end of the grant
	stored, err := s.store.saveTokens(ctx, &access, &refresh, now)
	if err != nil {
		s.storeFailed(writer, "store tokens", err)
		return
	}
	if !stored {
		writeOAuthError(writer, http.StatusBadRequest, "invalid_grant", "the connection was ended")
		return
	}

	// nothing schedules the housekeeping; a failure of it must not fail a sign-in that worked
	if err := s.store.deleteExpired(context.WithoutCancel(ctx), now); err != nil {
		slog.Warn("MCP sign-in: cannot drop expired credentials", "error", err)
	}

	writeOAuthJSON(writer, http.StatusOK, map[string]any{
		"access_token":  accessToken,
		"token_type":    "Bearer",
		"expires_in":    int(access.expiresAt.Sub(now).Seconds()),
		"refresh_token": refreshToken,
		"scope":         oauthScope,
	})
}

// revoke is RFC 7009: either token of a grant ends the whole of it. An unknown token answers 200 as well.
func (s *OAuthServer) revoke(writer http.ResponseWriter, request *http.Request) {
	request.Body = http.MaxBytesReader(writer, request.Body, maxOAuthBodySize)
	if err := request.ParseForm(); err != nil {
		writeOAuthError(writer, http.StatusBadRequest, "invalid_request", "the body is not a form")
		return
	}
	ctx := request.Context()
	grantId, clientId, err := s.store.grantOf(ctx, hashCredential(request.PostForm.Get("token")))
	if err != nil {
		s.storeFailed(writer, "read a token", err)
		return
	}
	if grantId != "" && clientId == request.PostForm.Get("client_id") {
		if err := s.store.endGrant(ctx, grantId, endedByClient, s.now()); err != nil {
			s.storeFailed(writer, "end a grant", err)
			return
		}
	}
	writer.Header().Set("Cache-Control", "no-store")
	writer.WriteHeader(http.StatusOK)
}

func (s *OAuthServer) storeFailed(writer http.ResponseWriter, action string, err error) {
	slog.Error("MCP sign-in: cannot "+action, "error", err)
	writeOAuthError(writer, http.StatusServiceUnavailable, "temporarily_unavailable", "IJ Perf cannot reach its database")
}

// isFromThisMachine tells a direct connection from a loopback address. A request that came through a proxy is
// not one, whatever the proxy's own address is.
func isFromThisMachine(request *http.Request) bool {
	if request.Header.Get("X-Forwarded-For") != "" || request.Header.Get("X-Real-IP") != "" {
		return false
	}
	host, _, err := net.SplitHostPort(request.RemoteAddr)
	if err != nil {
		return false
	}
	address := net.ParseIP(host)
	return address != nil && address.IsLoopback()
}

func writeOAuthJSON(writer http.ResponseWriter, status int, body any) {
	writer.Header().Set("Content-Type", "application/json")
	writer.Header().Set("Cache-Control", "no-store")
	writer.WriteHeader(status)
	if err := json.NewEncoder(writer).Encode(body); err != nil {
		slog.Warn("MCP sign-in: cannot write an answer", "error", err)
	}
}

func writeOAuthError(writer http.ResponseWriter, status int, code string, description string) {
	writeOAuthJSON(writer, status, map[string]string{"error": code, "error_description": description})
}

// newCredential makes an opaque secret of 32 random bytes.
func newCredential(prefix string) string {
	secret := make([]byte, 32)
	// crypto/rand does not fail on the platforms Go supports
	_, _ = rand.Read(secret)
	return prefix + base64.RawURLEncoding.EncodeToString(secret)
}

func hashCredential(credential string) string {
	sum := sha256.Sum256([]byte(credential))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// verifyCodeChallenge is RFC 7636 S256.
func verifyCodeChallenge(verifier string, challenge string) bool {
	if verifier == "" || challenge == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(hashCredential(verifier)), []byte(challenge)) == 1
}

func isLoopbackHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// isAllowedRedirectURI is RFC 8252 7: http on loopback, https, or a scheme of the client's own. An http address
// elsewhere would hand the code to whoever owns that host.
func isAllowedRedirectURI(value string) bool {
	if value == "" || len(value) > maxRedirectURISize {
		return false
	}
	target, err := url.Parse(value)
	if err != nil || !target.IsAbs() || target.Fragment != "" || strings.Contains(value, "#") {
		return false
	}
	switch strings.ToLower(target.Scheme) {
	case "https":
		return target.Hostname() != ""
	case "http":
		return isLoopbackHost(strings.ToLower(target.Hostname()))
	case "javascript", "data", "file", "blob", "about", "vbscript", "ws", "wss", "ftp":
		// schemes a browser acts on by itself are not a client's own
		return false
	default:
		return true
	}
}

func isLoopbackRedirectURI(value string) bool {
	target, err := url.Parse(value)
	return err == nil && target.Scheme == "http" && isLoopbackHost(strings.ToLower(target.Hostname()))
}

// matchesRedirectURI compares exactly, but for the port of a loopback address: a native client listens on a port
// that is free at the moment (RFC 8252 7.3).
func matchesRedirectURI(registered []string, requested string) bool {
	if slices.Contains(registered, requested) {
		return true
	}
	target, err := url.Parse(requested)
	if err != nil || !isLoopbackRedirectURI(requested) || target.Fragment != "" {
		return false
	}
	for _, candidate := range registered {
		known, err := url.Parse(candidate)
		if err == nil && known.Scheme == "http" && known.Hostname() == target.Hostname() && known.User == nil && target.User == nil &&
			known.Path == target.Path && known.RawQuery == target.RawQuery {
			return true
		}
	}
	return false
}

// redirectHostOf is what the authorize page shows as the place the browser goes to next. The name of a client is
// text the client chose; this is the one thing checked against its registration.
func redirectHostOf(redirectURI string) string {
	target, err := url.Parse(redirectURI)
	if err != nil {
		return redirectURI
	}
	if target.Scheme == "http" || target.Scheme == "https" {
		return target.Host
	}
	return target.Scheme + "://" + target.Host
}
