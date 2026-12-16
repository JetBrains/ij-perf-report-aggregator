// Package incidents is IJ Perf's gateway to the quality incidents of Detective (Quality-Incidents-MVP.openapi.yaml):
// the dashboard calls /api/v1/incidents* here, and the gateway calls Detective for the signed-in person.
package incidents

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	contract "github.com/JetBrains/ij-perf-report-aggregator/pkg/incidents"
)

// Path is the prefix of the user operations of the contract; Detective serves the same paths.
const Path = "/api/v1/incidents"

const (
	maxBody           = 256 << 10
	assertionLifetime = 2 * time.Minute
	minSecretBytes    = 32
	acceptRiskRole    = "incidents:accept-risk"
)

// Config is how the gateway reaches Detective and how it names the person: a gateway token and a short-lived HS256
// assertion with the shared secret, issuer and audience Detective verifies.
type Config struct {
	DetectiveURL string
	Token        string
	Secret       []byte
	Issuer       string
	Audience     string
	// AcceptRiskUsers are the emails that get the role to resolve an incident as ACCEPTED_RISK.
	AcceptRiskUsers []string
	// LocalUser is the person of a request without a credential: a developer's machine with authentication off.
	// Never set in a deployment.
	LocalUser string

	Client *http.Client
	Now    func() time.Time
}

// ConfigFromEnv reads DETECTIVE_INCIDENTS_URL, DETECTIVE_INCIDENTS_GATEWAY_TOKEN and INCIDENT_ASSERTION_SECRET (32+
// bytes), with INCIDENT_ASSERTION_ISSUER (default "ijperf"), INCIDENT_ASSERTION_AUDIENCE (default
// "detective-incidents"), INCIDENT_ACCEPT_RISK_USERS (comma-separated emails) and INCIDENT_LOCAL_USER. Without the
// first three the gateway is off.
func ConfigFromEnv() (Config, bool, error) {
	config := Config{
		DetectiveURL:    strings.TrimRight(strings.TrimSpace(os.Getenv("DETECTIVE_INCIDENTS_URL")), "/"),
		Token:           strings.TrimSpace(os.Getenv("DETECTIVE_INCIDENTS_GATEWAY_TOKEN")),
		Secret:          []byte(os.Getenv("INCIDENT_ASSERTION_SECRET")),
		Issuer:          envOr("INCIDENT_ASSERTION_ISSUER", "ijperf"),
		Audience:        envOr("INCIDENT_ASSERTION_AUDIENCE", "detective-incidents"),
		AcceptRiskUsers: splitList(os.Getenv("INCIDENT_ACCEPT_RISK_USERS")),
		LocalUser:       strings.TrimSpace(os.Getenv("INCIDENT_LOCAL_USER")),
	}
	if config.DetectiveURL == "" || config.Token == "" || len(config.Secret) == 0 {
		return config, false, nil
	}
	if len(config.Secret) < minSecretBytes {
		return config, false, fmt.Errorf("INCIDENT_ASSERTION_SECRET must have at least %d bytes", minSecretBytes)
	}
	return config, true, nil
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func splitList(value string) []string {
	var out []string
	for item := range strings.SplitSeq(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// Identify names the person of a request by email, or fails when the request does not come from a person.
type Identify func(*http.Request) (string, error)

var errNoPerson = errors.New("sign in to act on incidents")

// Handler serves the user operations by calling Detective for the person that identify names.
func Handler(config Config, identify Identify) http.Handler {
	config = config.withDefaults()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodPost && r.Method != http.MethodPatch {
			w.Header().Set("Allow", "GET, POST, PATCH")
			writeError(w, http.StatusMethodNotAllowed, "invalid", "use GET, POST or PATCH")
			return
		}
		person, ok := personOf(w, r, config, identify)
		if !ok {
			return
		}
		body, ok := readBody(w, r)
		if !ok {
			return
		}
		forward(w, r, config, person, body)
	})
}

// personOf is the person of r, or LocalUser; otherwise it answers 401.
func personOf(w http.ResponseWriter, r *http.Request, config Config, identify Identify) (string, bool) {
	person, err := identify(r)
	if err == nil && person != "" {
		return person, true
	}
	if config.LocalUser != "" {
		return config.LocalUser, true
	}
	writeError(w, http.StatusUnauthorized, "unauthenticated", errNoPerson.Error())
	return "", false
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid", "cannot read the body")
		return nil, false
	}
	if len(body) > maxBody {
		writeError(w, http.StatusRequestEntityTooLarge, "invalid", "body too large")
		return nil, false
	}
	return body, true
}

func forward(w http.ResponseWriter, r *http.Request, config Config, person string, body []byte) {
	target := config.DetectiveURL + r.URL.Path
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	var reader io.Reader = http.NoBody
	if len(body) > 0 {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, target, reader)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid", "bad request")
		return
	}
	req.Header.Set("Authorization", "Bearer "+config.Token)
	req.Header.Set("X-Actor-Assertion", config.assertion(person))
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if value := r.Header.Get("If-Match"); value != "" {
		req.Header.Set("If-Match", value)
	}
	if r.Method != http.MethodGet {
		key := r.Header.Get("Idempotency-Key")
		if key == "" {
			key = randomKey()
		}
		req.Header.Set("Idempotency-Key", key)
	}

	resp, err := config.Client.Do(req)
	if err != nil {
		slog.Warn("incidents: Detective is unavailable", "error", err, "path", r.URL.Path)
		writeError(w, http.StatusServiceUnavailable, "unavailable", "Detective is unavailable")
		return
	}
	defer resp.Body.Close()
	for _, header := range []string{"Content-Type", "ETag", "Retry-After"} {
		if value := resp.Header.Get(header); value != "" {
			w.Header().Set(header, value)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (c Config) withDefaults() Config {
	if c.Client == nil {
		c.Client = &http.Client{Timeout: 30 * time.Second}
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return c
}

// call sends body as JSON to Detective's path for person and decodes a 2xx answer into out; a refusal is a
// *contract.StatusError.
func (c Config) call(ctx context.Context, method, path, person string, body, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.DetectiveURL+path, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("X-Actor-Assertion", c.assertion(person))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Client.Do(req)
	if err != nil {
		return fmt.Errorf("send: %w", err)
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 300 {
		return &contract.StatusError{Status: resp.StatusCode, Body: answer}
	}
	return json.Unmarshal(answer, out)
}

// assertion is the compact JWS Detective verifies: HS256 over the issuer, audience, person, roles and a short lifetime.
func (c Config) assertion(person string) string {
	now := c.Now().Unix()
	roles := []string{}
	if slices.ContainsFunc(c.AcceptRiskUsers, func(user string) bool { return strings.EqualFold(user, person) }) {
		roles = append(roles, acceptRiskRole)
	}
	claims := map[string]any{
		"iss": c.Issuer, "aud": c.Audience, "sub": person, "iat": now, "exp": now + int64(assertionLifetime.Seconds()),
		"teams": []string{}, "roles": roles,
	}
	header, _ := json.Marshal(map[string]string{"alg": "HS256", "typ": "JWT"})
	payload, _ := json.Marshal(claims)
	enc := base64.RawURLEncoding
	signing := enc.EncodeToString(header) + "." + enc.EncodeToString(payload)
	mac := hmac.New(sha256.New, c.Secret)
	mac.Write([]byte(signing))
	return signing + "." + enc.EncodeToString(mac.Sum(nil))
}

func randomKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": message})
}
