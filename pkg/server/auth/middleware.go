package auth

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Mode says what happens to a request without an accepted credential (AT-5867).
type Mode string

const (
	// ModeOff checks nothing; it is the default, so a local backend needs no credentials.
	ModeOff Mode = "off"
	// ModeLog lets every request through and logs the ones ModeEnforce would reject.
	ModeLog Mode = "log"
	// ModeEnforce answers 401 to a request without an accepted credential.
	ModeEnforce Mode = "enforce"
)

const (
	logRepeatInterval = 10 * time.Minute
	maxLoggedCallers  = 10_000
)

// ConfigFromEnv reads AUTH_MODE, AUTH_SPACE_URL, AUTH_SPACE_APPLICATIONS (name=clientId, comma-separated),
// AUTH_SPACE_SIGN_IN_CLIENT_ID, AUTH_SPACE_USER_APPLICATIONS (name=clientId, comma-separated), AUTH_SPACE_CLIENT_SECRET, AUTH_EMAIL_DOMAINS (comma-separated), AUTH_OAUTH_ISSUER,
// AUTH_OAUTH_AUTHORIZE_ORIGIN, AUTH_OAUTH_LOCAL_USER and AUTH_ENFORCED_PATHS (comma-separated).
func ConfigFromEnv() (Config, error) {
	config := Config{
		Mode:                  Mode(strings.ToLower(strings.TrimSpace(os.Getenv("AUTH_MODE")))),
		SpaceURL:              envOr("AUTH_SPACE_URL", "https://jetbrains.team"),
		SpaceApplications:     make(map[string]string),
		SpaceUserApplications: make(map[string]string),
		SpaceSignInClientId:   strings.TrimSpace(os.Getenv("AUTH_SPACE_SIGN_IN_CLIENT_ID")),
		SpaceClientSecret:     strings.TrimSpace(os.Getenv("AUTH_SPACE_CLIENT_SECRET")),
		EmailDomains:          splitList(envOr("AUTH_EMAIL_DOMAINS", "jetbrains.com")),
		OAuthIssuer:           strings.TrimSpace(os.Getenv("AUTH_OAUTH_ISSUER")),
		OAuthAuthorizeOrigin:  strings.TrimSpace(os.Getenv("AUTH_OAUTH_AUTHORIZE_ORIGIN")),
		OAuthLocalUser:        strings.ToLower(strings.TrimSpace(os.Getenv("AUTH_OAUTH_LOCAL_USER"))),
		EnforcedPaths:         splitList(os.Getenv("AUTH_ENFORCED_PATHS")),
	}
	switch config.Mode {
	case "":
		config.Mode = ModeOff
	case ModeOff, ModeLog, ModeEnforce:
	default:
		return config, fmt.Errorf("AUTH_MODE must be off, log or enforce, got %q", config.Mode)
	}

	if err := readApplications("AUTH_SPACE_APPLICATIONS", config.SpaceApplications); err != nil {
		return config, err
	}
	if err := readApplications("AUTH_SPACE_USER_APPLICATIONS", config.SpaceUserApplications); err != nil {
		return config, err
	}
	return config, nil
}

// readApplications adds the name=clientId entries of a comma-separated variable to byClientId.
func readApplications(variable string, byClientId map[string]string) error {
	for _, entry := range splitList(os.Getenv(variable)) {
		name, clientId, ok := strings.Cut(entry, "=")
		name, clientId = strings.TrimSpace(name), strings.TrimSpace(clientId)
		if !ok || name == "" || clientId == "" {
			return fmt.Errorf("%s entry %q is not name=clientId", variable, entry)
		}
		byClientId[clientId] = name
	}
	return nil
}

func envOr(key string, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func splitList(value string) []string {
	var result []string
	for item := range strings.SplitSeq(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			result = append(result, item)
		}
	}
	return result
}

// NewMiddleware returns nil for ModeOff. isExempt names the paths that stay open in every mode.
func NewMiddleware(config Config, isExempt func(path string) bool) func(http.Handler) http.Handler {
	return Middleware(NewAuthenticator(config), isExempt)
}

// Middleware is NewMiddleware for an authenticator that OAuthServer shares.
func Middleware(authenticator *Authenticator, isExempt func(path string) bool) func(http.Handler) http.Handler {
	config := authenticator.config
	if config.Mode == ModeOff || config.Mode == "" {
		return nil
	}

	rejected := &rejectionLog{now: config.Now, lastLogged: make(map[string]time.Time)}
	// RFC 9728: the 401 tells an MCP client where to read how it signs in
	challenge := "Bearer"
	if authenticator.OAuthEnabled() {
		challenge = `Bearer resource_metadata="` + config.OAuthIssuer + protectedResourceMetadataPath + `"`
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if isExempt(request.URL.Path) {
				next.ServeHTTP(writer, request)
				return
			}

			_, err := authenticator.Authenticate(request)
			if err == nil {
				next.ServeHTTP(writer, request)
				return
			}

			enforce := config.Mode == ModeEnforce || isEnforcedPath(config.EnforcedPaths, request.URL.Path)
			rejected.record(request, err, enforce)
			switch {
			case !enforce:
				next.ServeHTTP(writer, request)
			case errors.Is(err, errUnavailable):
				http.Error(writer, "Authentication is temporarily unavailable", http.StatusServiceUnavailable)
			default:
				if request.Header.Get("Authorization") != "" {
					// the client had a token and it was refused: it should refresh or sign in again
					writer.Header().Set("WWW-Authenticate", challenge+`, error="invalid_token"`)
				} else {
					writer.Header().Set("WWW-Authenticate", challenge)
				}
				http.Error(writer, "Unauthorized", http.StatusUnauthorized)
			}
		})
	}
}

func isEnforcedPath(prefixes []string, path string) bool {
	for _, prefix := range prefixes {
		if path == prefix || strings.HasPrefix(path, strings.TrimSuffix(prefix, "/")+"/") {
			return true
		}
	}
	return false
}

// rejectionLog logs one line per caller, route and reason in logRepeatInterval, so that the log of ModeLog is a
// list of the callers that still need a credential and not a line per chart query. For /api/mcp a line also says
// what the caller asked for, see mcpCall, and there is one per method, tool and client name: the project is of the
// first call only.
type rejectionLog struct {
	now func() time.Time

	mu         sync.Mutex
	lastLogged map[string]time.Time
}

func (l *rejectionLog) record(request *http.Request, err error, enforced bool) {
	host := request.Host
	route := routeOf(request.URL.Path)
	client := clientAddress(request)
	userAgent := request.UserAgent()
	reason := err.Error()
	call := readMcpCall(request)

	key := strings.Join([]string{host, request.Method, route, client, userAgent, reason, call.method, call.client, call.tool}, "\x00")
	now := l.now()
	l.mu.Lock()
	last, seen := l.lastLogged[key]
	isRepeat := seen && now.Sub(last) < logRepeatInterval
	if !isRepeat {
		if len(l.lastLogged) >= maxLoggedCallers {
			clear(l.lastLogged)
		}
		l.lastLogged[key] = now
	}
	l.mu.Unlock()
	if isRepeat {
		return
	}

	slog.Warn("unauthenticated request", append([]any{
		"enforced", enforced,
		"host", host,
		"method", request.Method,
		"route", route,
		"client", client,
		"userAgent", userAgent,
		"reason", reason,
	}, call.logFields()...)...)
}

// routeOf keeps the first three segments of a path and masks a long one: the query API carries its payload in the
// path, which would make every request a route of its own.
func routeOf(path string) string {
	segments := strings.Split(strings.Trim(path, "/"), "/")
	if len(segments) > 3 {
		segments = segments[:3]
	}
	for i, segment := range segments {
		if len(segment) > 40 {
			segments[i] = "*"
		}
	}
	return "/" + strings.Join(segments, "/")
}

func clientAddress(request *http.Request) string {
	if forwarded := request.Header.Get("X-Forwarded-For"); forwarded != "" {
		first, _, _ := strings.Cut(forwarded, ",")
		return strings.TrimSpace(first)
	}
	if host, _, err := net.SplitHostPort(request.RemoteAddr); err == nil {
		return host
	}
	return request.RemoteAddr
}
