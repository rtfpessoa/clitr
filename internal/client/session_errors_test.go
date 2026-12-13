package client

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

const (
	testSessionPath = "/api/v1/auth/web/session"
	testAccountPath = "/api/v2/auth/account"
)

type authAPI struct {
	failPath   string
	status     int
	body       string
	retryAfter string
	logins     int
}

func (a *authAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == webLoginV2Path {
		a.logins++
	}
	switch {
	case r.URL.Path == a.failPath:
		if a.retryAfter != "" {
			w.Header().Set("Retry-After", a.retryAfter)
		}
		w.WriteHeader(a.status)
		_, _ = w.Write([]byte(a.body))
	case r.URL.Path == testSessionPath:
	case r.URL.Path == testAccountPath:
		_, _ = w.Write([]byte(`{}`))
	case r.URL.Path == webLoginV2Path:
		_, _ = w.Write([]byte(`{"processId":"p"}`))
	default:
		_, _ = w.Write([]byte(`{"status":"CONFIRMED"}`))
	}
}

func newClientWithSession(t *testing.T) *Client {
	t.Helper()
	keyring.MockInit()
	dir := t.TempDir()
	writeCookieFile(t, dir, `[{"n":"tr_session","v":"saved","p":"/"}]`)
	c := newSavingClient(t, dir)
	c.SetStdinReader(strings.NewReader("1234\n"))
	return c
}

func hasSavedSession() bool {
	_, err := keyring.Get(keyringService, keyringKeyPfx+testPhone)
	return err == nil
}

func TestAuthenticateClient_WhenSavedSessionFails(t *testing.T) {
	tests := []struct {
		name         string
		status       int
		body         string
		wantLogin    bool
		wantSession  bool
		wantCooldown bool
	}{
		{name: "should log in when unauthorized", status: http.StatusUnauthorized, wantLogin: true},
		{name: "should log in on authentication error", status: http.StatusBadRequest, body: `{"error":"AUTHENTICATION_ERROR"}`, wantLogin: true},
		{name: "should log in and keep session when forbidden", status: http.StatusForbidden, wantLogin: true, wantSession: true},
		{name: "should stop when server fails", status: http.StatusBadGateway, wantSession: true},
		{name: "should stop and wait when rate limited", status: http.StatusTooManyRequests, wantSession: true, wantCooldown: true},
	}
	for _, path := range []string{testSessionPath, testAccountPath} {
		for _, tt := range tests {
			t.Run(path+"/"+tt.name, func(t *testing.T) {
				c := newClientWithSession(t)
				api := &authAPI{failPath: path, status: tt.status, body: tt.body}
				stubAPI(c, api.ServeHTTP)

				err := c.AuthenticateClient()

				assert.Equal(t, tt.wantLogin, err == nil, "error: %v", err)
				assert.Equal(t, tt.wantLogin, api.logins == 1)
				assert.Equal(t, tt.wantSession, hasSavedSession())
				assert.Equal(t, tt.wantCooldown, c.remainingLoginCooldown() > 0)
			})
		}
	}
}

func TestAuthenticateClient_ShouldKeepSessionWhenNetworkFails(t *testing.T) {
	errNetwork := errors.New("connection refused")
	c := newClientWithSession(t)
	c.httpClient.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errNetwork })

	require.ErrorIs(t, c.AuthenticateClient(), errNetwork)

	assert.True(t, hasSavedSession())
}

func TestAuthenticateClient_ShouldLogInWhenSessionCannotBeDeleted(t *testing.T) {
	c := newClientWithSession(t)
	failKeyring(t, errors.New("keyring unavailable"))
	api := &authAPI{failPath: testSessionPath, status: http.StatusUnauthorized}
	stubAPI(c, api.ServeHTTP)

	require.NoError(t, c.AuthenticateClient())

	assert.Equal(t, 1, api.logins)
}

func TestAuthenticateClient_ShouldStartCooldownWhenLoginIsRateLimited(t *testing.T) {
	for _, path := range []string{webLoginV2Path, webLoginV2Path + "/processes/p"} {
		t.Run(path, func(t *testing.T) {
			dir := t.TempDir()
			c, err := NewClient(testPhone, dir, false)
			require.NoError(t, err)
			c.SetStdinReader(strings.NewReader("1234\n"))
			api := &authAPI{failPath: path, status: http.StatusTooManyRequests, retryAfter: "60"}
			stubAPI(c, api.ServeHTTP)

			var rateLimitErr *RateLimitError
			require.ErrorAs(t, c.AuthenticateClient(), &rateLimitErr)
			assert.Equal(t, time.Minute, rateLimitErr.RetryAfter)
			require.ErrorContains(t, c.AuthenticateClient(), "login blocked after a rate limit")

			assert.Equal(t, 1, api.logins)
			assert.LessOrEqual(t, c.remainingLoginCooldown(), time.Minute)
		})
	}
}

func TestAuthenticateClient_ShouldResumeSessionDuringCooldown(t *testing.T) {
	c := newClientWithSession(t)
	require.NoError(t, c.saveLoginCooldown(time.Minute))
	stubAPI(c, (&authAPI{}).ServeHTTP)

	require.NoError(t, c.AuthenticateClient())

	assert.Positive(t, c.remainingLoginCooldown())
}

func TestAuthenticateClient_ShouldClearExpiredCooldownAfterLogin(t *testing.T) {
	c, err := NewClient(testPhone, t.TempDir(), false)
	require.NoError(t, err)
	require.NoError(t, c.saveLoginCooldown(-time.Minute))
	c.SetStdinReader(strings.NewReader("1234\n"))
	stubAPI(c, (&authAPI{}).ServeHTTP)

	require.NoError(t, c.AuthenticateClient())

	assert.NoFileExists(t, c.cooldownPath())
}

func TestRemainingLoginCooldown(t *testing.T) {
	tests := map[string]struct {
		content string
		want    time.Duration
	}{
		"should ignore corrupt file":       {content: "invalid"},
		"should ignore expired time":       {content: `{"retryAt":"2020-01-01T00:00:00Z"}`},
		"should ignore time too far ahead": {content: `{"retryAt":"9999-01-01T00:00:00Z"}`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			c, err := NewClient(testPhone, t.TempDir(), false)
			require.NoError(t, err)
			require.NoError(t, os.MkdirAll(filepath.Dir(c.cooldownPath()), 0o700))
			require.NoError(t, os.WriteFile(c.cooldownPath(), []byte(tt.content), 0o600))

			assert.Equal(t, tt.want, c.remainingLoginCooldown())
		})
	}
}

func TestLoginCooldown_ShouldAcceptLongestWait(t *testing.T) {
	c, err := NewClient(testPhone, t.TempDir(), false)
	require.NoError(t, err)

	require.NoError(t, c.saveLoginCooldown(maxLoginCooldown))

	assert.InDelta(t, maxLoginCooldown, c.remainingLoginCooldown(), float64(time.Minute))
}

func TestSettings_ShouldShortenLargeErrorBody(t *testing.T) {
	c := newClientWithSession(t)
	api := &authAPI{failPath: testAccountPath, status: http.StatusForbidden, body: strings.Repeat("x", maxV2ResponseBytes)}
	stubAPI(c, api.ServeHTTP)

	_, err := c.Settings()

	require.ErrorContains(t, err, "status 403")
	assert.Less(t, len(err.Error()), 2*maxErrorBodyBytes)
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tests := map[string]time.Duration{
		"":                              defaultLoginCooldown,
		"invalid":                       defaultLoginCooldown,
		"-5":                            defaultLoginCooldown,
		"90":                            90 * time.Second,
		"9223372036854775807":           maxLoginCooldown,
		"Thu, 01 Jan 2026 00:02:00 GMT": 2 * time.Minute,
		"Wed, 31 Dec 2025 00:00:00 GMT": defaultLoginCooldown,
	}
	for value, want := range tests {
		t.Run(value, func(t *testing.T) {
			assert.Equal(t, want, parseRetryAfter(value, now))
		})
	}
}
