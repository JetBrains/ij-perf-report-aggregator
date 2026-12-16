package incidents

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testSecret = "a-test-secret-of-at-least-32-bytes!"

type seen struct {
	method, path, query, body string
	header                    http.Header
}

func detective(t *testing.T, status int, answer string) (*httptest.Server, *seen) {
	t.Helper()
	var got seen
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = seen{r.Method, r.URL.Path, r.URL.RawQuery, string(body), r.Header.Clone()}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"7"`)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	t.Cleanup(server.Close)
	return server, &got
}

func config(url string) Config {
	return Config{
		DetectiveURL: url, Token: "gateway", Secret: []byte(testSecret), Issuer: "ijperf", Audience: "detective-incidents",
		AcceptRiskUsers: []string{"Lead@example.com"},
		Now:             func() time.Time { return time.Unix(1_800_000_000, 0) },
	}
}

func asPerson(email string) Identify {
	return func(*http.Request) (string, error) { return email, nil }
}

func claimsOf(t *testing.T, token string) map[string]any {
	t.Helper()
	parts := strings.Split(token, ".")
	require.Len(t, parts, 3)
	mac := hmac.New(sha256.New, []byte(testSecret))
	mac.Write([]byte(parts[0] + "." + parts[1]))
	assert.Equal(t, base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), parts[2], "signature")
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)
	var claims map[string]any
	require.NoError(t, json.Unmarshal(payload, &claims))
	return claims
}

func TestGatewayForwardsAWriteForThePerson(t *testing.T) {
	t.Parallel()
	server, got := detective(t, http.StatusOK, `{"summary":{"key":"QI-1"}}`)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/incidents/QI-1/transitions?x=1", strings.NewReader(`{"to":"VERIFYING"}`))
	request.Header.Set("If-Match", `"6"`)
	request.Header.Set("Idempotency-Key", "k-1")
	response := httptest.NewRecorder()

	Handler(config(server.URL), asPerson("alice@example.com")).ServeHTTP(response, request)

	assert.Equal(t, http.StatusOK, response.Code)
	assert.Equal(t, `"7"`, response.Header().Get("ETag"))
	assert.JSONEq(t, `{"summary":{"key":"QI-1"}}`, response.Body.String())
	assert.Equal(t, http.MethodPost, got.method)
	assert.Equal(t, "/api/v1/incidents/QI-1/transitions", got.path)
	assert.Equal(t, "x=1", got.query)
	assert.JSONEq(t, `{"to":"VERIFYING"}`, got.body)
	assert.Equal(t, "Bearer gateway", got.header.Get("Authorization"))
	assert.Equal(t, `"6"`, got.header.Get("If-Match"))
	assert.Equal(t, "k-1", got.header.Get("Idempotency-Key"))

	claims := claimsOf(t, got.header.Get("X-Actor-Assertion"))
	assert.Equal(t, "alice@example.com", claims["sub"])
	assert.Equal(t, "ijperf", claims["iss"])
	assert.Equal(t, "detective-incidents", claims["aud"])
	assert.InDelta(t, 1_800_000_000, claims["iat"], 0)
	assert.InDelta(t, 1_800_000_120, claims["exp"], 0)
	assert.Empty(t, claims["roles"])
}

func TestGatewayGivesTheAcceptRiskRoleAndAKeyToEveryWrite(t *testing.T) {
	t.Parallel()
	server, got := detective(t, http.StatusOK, `{}`)
	request := httptest.NewRequest(http.MethodPatch, "/api/v1/incidents/QI-1", strings.NewReader(`{"title":"x"}`))
	Handler(config(server.URL), asPerson("lead@example.com")).ServeHTTP(httptest.NewRecorder(), request)

	assert.NotEmpty(t, got.header.Get("Idempotency-Key"))
	assert.Equal(t, []any{acceptRiskRole}, claimsOf(t, got.header.Get("X-Actor-Assertion"))["roles"])
}

func TestGatewayPassesDetectiveRefusals(t *testing.T) {
	t.Parallel()
	server, got := detective(t, http.StatusPreconditionFailed, `{"code":"stale","currentVersion":7}`)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/incidents", nil)
	response := httptest.NewRecorder()
	Handler(config(server.URL), asPerson("alice@example.com")).ServeHTTP(response, request)

	assert.Equal(t, http.StatusPreconditionFailed, response.Code)
	assert.JSONEq(t, `{"code":"stale","currentVersion":7}`, response.Body.String())
	assert.Empty(t, got.header.Get("Idempotency-Key"), "a read has no idempotency key")
}

func TestGatewayNeedsAPerson(t *testing.T) {
	t.Parallel()
	server, got := detective(t, http.StatusOK, `{}`)
	nobody := func(*http.Request) (string, error) { return "", errors.New("no credential") }

	response := httptest.NewRecorder()
	Handler(config(server.URL), nobody).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/incidents", nil))
	assert.Equal(t, http.StatusUnauthorized, response.Code)
	assert.Empty(t, got.path)

	local := config(server.URL)
	local.LocalUser = "dev@localhost"
	Handler(local, nobody).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/incidents", nil))
	assert.Equal(t, "dev@localhost", claimsOf(t, got.header.Get("X-Actor-Assertion"))["sub"])
}

func TestGatewayAnswersUnavailableWithoutDetective(t *testing.T) {
	t.Parallel()
	response := httptest.NewRecorder()
	Handler(config("http://127.0.0.1:1"), asPerson("alice@example.com")).
		ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/incidents", nil))
	assert.Equal(t, http.StatusServiceUnavailable, response.Code)
	assert.Contains(t, response.Body.String(), `"unavailable"`)
}

func TestGatewayRefusesOtherMethods(t *testing.T) {
	t.Parallel()
	response := httptest.NewRecorder()
	Handler(config("http://127.0.0.1:1"), asPerson("a")).ServeHTTP(response, httptest.NewRequest(http.MethodDelete, "/api/v1/incidents/QI-1", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, response.Code)
}

func TestConfigFromEnv(t *testing.T) {
	t.Setenv("DETECTIVE_INCIDENTS_URL", "https://detective.example/")
	t.Setenv("DETECTIVE_INCIDENTS_GATEWAY_TOKEN", "token")
	t.Setenv("INCIDENT_ASSERTION_SECRET", "")
	_, enabled, err := ConfigFromEnv()
	require.NoError(t, err)
	assert.False(t, enabled)

	t.Setenv("INCIDENT_ASSERTION_SECRET", "short")
	_, _, err = ConfigFromEnv()
	require.Error(t, err)

	t.Setenv("INCIDENT_ASSERTION_SECRET", testSecret)
	t.Setenv("INCIDENT_ACCEPT_RISK_USERS", " a@x , b@x ")
	c, enabled, err := ConfigFromEnv()
	require.NoError(t, err)
	assert.True(t, enabled)
	assert.Equal(t, "https://detective.example", c.DetectiveURL)
	assert.Equal(t, "ijperf", c.Issuer)
	assert.Equal(t, []string{"a@x", "b@x"}, c.AcceptRiskUsers)
}
