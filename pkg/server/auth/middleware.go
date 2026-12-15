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

// ConfigFromEnv reads AUTH_MODE, AUTH_SPACE_URL, AUTH_SPACE_APPLICATIONS (name=clientId, comma-separated) and
// AUTH_EMAIL_DOMAINS (comma-separated).
func ConfigFromEnv() (Config, error) {
	config := Config{
		Mode:              Mode(strings.ToLower(strings.TrimSpace(os.Getenv("AUTH_MODE")))),
		SpaceURL:          envOr("AUTH_SPACE_URL", "https://jetbrains.team"),
		SpaceApplications: make(map[string]string),
		EmailDomains:      splitList(envOr("AUTH_EMAIL_DOMAINS", "jetbrains.com")),
	}
	switch config.Mode {
	case "":
		config.Mode = ModeOff
	case ModeOff, ModeLog, ModeEnforce:
	default:
		return config, fmt.Errorf("AUTH_MODE must be off, log or enforce, got %q", config.Mode)
	}

	for _, entry := range splitList(os.Getenv("AUTH_SPACE_APPLICATIONS")) {
		name, clientId, ok := strings.Cut(entry, "=")
		name, clientId = strings.TrimSpace(name), strings.TrimSpace(clientId)
		if !ok || name == "" || clientId == "" {
			return config, fmt.Errorf("AUTH_SPACE_APPLICATIONS entry %q is not name=clientId", entry)
		}
		config.SpaceApplications[clientId] = name
	}
	return config, nil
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
	if config.Mode == ModeOff || config.Mode == "" {
		return nil
	}

	authenticator := NewAuthenticator(config)
	rejected := &rejectionLog{now: authenticator.config.Now, lastLogged: make(map[string]time.Time)}
	enforce := config.Mode == ModeEnforce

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

			rejected.record(request, err, enforce)
			switch {
			case !enforce:
				next.ServeHTTP(writer, request)
			case errors.Is(err, errUnavailable):
				http.Error(writer, "Authentication is temporarily unavailable", http.StatusServiceUnavailable)
			default:
				writer.Header().Set("WWW-Authenticate", "Bearer")
				http.Error(writer, "Unauthorized", http.StatusUnauthorized)
			}
		})
	}
}

// rejectionLog logs one line per caller, route and reason in logRepeatInterval, so that the log of ModeLog is a
// list of the callers that still need a credential and not a line per chart query.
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

	key := strings.Join([]string{host, request.Method, route, client, userAgent, reason}, "\x00")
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

	slog.Warn("unauthenticated request",
		"enforced", enforced,
		"host", host,
		"method", request.Method,
		"route", route,
		"client", client,
		"userAgent", userAgent,
		"reason", reason,
	)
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
