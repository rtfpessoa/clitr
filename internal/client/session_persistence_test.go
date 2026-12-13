package client

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// stubAPI answers requests to the real API host in memory, so cookie scoping
// behaves as it does in production.
func stubAPI(c *Client, handler http.HandlerFunc) {
	c.httpClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		handler(rec, req)
		return rec.Result(), nil
	})
}

func newSavingClient(t *testing.T, dataDir string) *Client {
	t.Helper()
	c, err := NewClient(testPhone, dataDir, true)
	require.NoError(t, err)
	return c
}

// sentCookies returns the values sent for each cookie name on a request to path.
func sentCookies(c *Client, path string) map[string][]string {
	sent := map[string][]string{}
	for _, cookie := range c.httpClient.Jar.Cookies(mustParseURL(defaultAPIHost + path)) {
		sent[cookie.Name] = append(sent[cookie.Name], cookie.Value)
	}
	return sent
}

func TestSavedSession_ShouldKeepCookieScopeWhenRestarted(t *testing.T) {
	const (
		accountPath = "/api/v2/auth/account"
		refreshPath = "/api/v1/auth/web/session"
	)
	tests := []struct {
		name        string
		setCookies  []string
		wantAccount map[string][]string
		wantRefresh map[string][]string
	}{
		{
			name:        "should send root cookie everywhere",
			setCookies:  []string{"tr_session=s; Path=/; Secure; HttpOnly"},
			wantAccount: map[string][]string{"tr_session": {"s"}},
			wantRefresh: map[string][]string{"tr_session": {"s"}},
		},
		{
			name:        "should keep narrow path",
			setCookies:  []string{"tr_session=s; Path=/", "tr_refresh=r; Path=/api/v1/auth/web/session"},
			wantAccount: map[string][]string{"tr_session": {"s"}},
			wantRefresh: map[string][]string{"tr_session": {"s"}, "tr_refresh": {"r"}},
		},
		{
			name:        "should keep parent domain",
			setCookies:  []string{"tr_session=s; Path=/; Domain=traderepublic.com"},
			wantAccount: map[string][]string{"tr_session": {"s"}},
			wantRefresh: map[string][]string{"tr_session": {"s"}},
		},
		{
			name:        "should drop expired and deleted cookies",
			setCookies:  []string{"tr_session=s; Path=/", "a=1; Path=/; Max-Age=0", "b=1; Path=/; Expires=Thu, 01 Jan 1970 00:00:00 GMT"},
			wantAccount: map[string][]string{"tr_session": {"s"}},
			wantRefresh: map[string][]string{"tr_session": {"s"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keyring.MockInit()
			dir := t.TempDir()
			first := newSavingClient(t, dir)
			stubAPI(first, func(w http.ResponseWriter, _ *http.Request) {
				for _, cookie := range tt.setCookies {
					w.Header().Add("Set-Cookie", cookie)
				}
			})
			require.NoError(t, first.refreshWebSession())

			second := newSavingClient(t, dir)

			assert.Equal(t, tt.wantAccount, sentCookies(second, accountPath))
			assert.Equal(t, tt.wantRefresh, sentCookies(second, refreshPath))
		})
	}
}

func TestSavedSession_ShouldReplaceCookieWhenServerRotatesIt(t *testing.T) {
	for _, attributes := range []string{"; Path=/", "; Path=/; Domain=traderepublic.com"} {
		t.Run(attributes, func(t *testing.T) {
			keyring.MockInit()
			dir := t.TempDir()
			for _, value := range []string{"old", "new"} {
				c := newSavingClient(t, dir)
				stubAPI(c, func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Add("Set-Cookie", "tr_session="+value+attributes)
				})
				require.NoError(t, c.refreshWebSession())
			}

			restarted := newSavingClient(t, dir)

			assert.Equal(t, map[string][]string{"tr_session": {"new"}}, sentCookies(restarted, "/api/v2/auth/account"))
		})
	}
}

func TestLoadCookies_ShouldIgnoreCookiesSavedWithoutScope(t *testing.T) {
	keyring.MockInit()
	require.NoError(t, keyring.Set(keyringService, keyringKeyPfx+testPhone, `[{"n":"tr_session","v":"stale"}]`))

	c := newSavingClient(t, t.TempDir())

	assert.Empty(t, sentCookies(c, "/api/v1/auth/web/session"))
}

func TestLogin_ShouldDiscardPreviousCookies(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	path := writeCookieFile(t, dir, `[{"n":"tr_session","v":"stale","p":"/"}]`)
	c := newSavingClient(t, dir)
	require.NoFileExists(t, path)
	c.SetStdinReader(strings.NewReader("1234\n"))
	stubAPI(c, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/auth/web/session":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("AUTHENTICATION_ERROR"))
		case webLoginV2Path:
			assert.Empty(t, r.Cookies())
			_, _ = w.Write([]byte(`{"processId":"p"}`))
		default:
			w.Header().Add("Set-Cookie", "tr_session=fresh; Path=/; Domain=traderepublic.com")
			_, _ = w.Write([]byte(`{"status":"CONFIRMED"}`))
		}
	})

	require.NoError(t, c.AuthenticateClient())

	assert.Equal(t, map[string][]string{"tr_session": {"fresh"}}, sentCookies(newSavingClient(t, dir), "/api/v2/auth/account"))
}

func TestSavedSession_ShouldIgnoreCookiesFromOtherHosts(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	c := newSavingClient(t, dir)
	stubAPI(c, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host == "login.example.com" {
			w.Header().Add("Set-Cookie", "tr_session=foreign; Path=/")
			return
		}
		w.Header().Add("Set-Cookie", "tr_session=s; Path=/")
		w.Header().Set("Location", "https://login.example.com/")
		w.WriteHeader(http.StatusFound)
	})
	require.NoError(t, c.refreshWebSession())

	restarted := newSavingClient(t, dir)

	assert.Equal(t, map[string][]string{"tr_session": {"s"}}, sentCookies(restarted, "/api/v2/auth/account"))
}

func TestSavedSession_ShouldKeepQuotedValue(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	c := newSavingClient(t, dir)
	stubAPI(c, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Add("Set-Cookie", `tr_session="s"; Path=/`)
	})
	require.NoError(t, c.refreshWebSession())

	cookies := newSavingClient(t, dir).httpClient.Jar.Cookies(mustParseURL(defaultAPIHost))

	require.Len(t, cookies, 1)
	assert.Equal(t, `tr_session="s"`, cookies[0].String())
}

func TestLoadCookies_ShouldDeleteLegacyFileWithoutUsableCookies(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	path := writeCookieFile(t, dir, `[{"n":"tr_session","v":"stale"}]`)

	c := newSavingClient(t, dir)

	assert.NoFileExists(t, path)
	assert.Empty(t, c.jar.snapshot())
	_, err := keyring.Get(keyringService, keyringKeyPfx+testPhone)
	assert.ErrorIs(t, err, keyring.ErrNotFound)
}
