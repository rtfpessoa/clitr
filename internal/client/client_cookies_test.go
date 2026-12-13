package client

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

const testPhone = "+1234567890"

func seedCookieFile(t *testing.T, dataDir, content string) string {
	t.Helper()
	path := filepath.Join(dataDir, "auth", "cookies."+testPhone+".json")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func failKeyring(t *testing.T, err error) {
	t.Helper()
	keyring.MockInitWithError(err)
	t.Cleanup(keyring.MockInit)
}

func TestResetCookies(t *testing.T) {
	errUnavailable := errors.New("keyring unavailable")
	tests := []struct {
		name       string
		keyringErr error
		stored     bool
	}{
		{name: "should delete both copies when keyring has a session", stored: true},
		{name: "should delete file when keyring is empty"},
		{name: "should delete file and report error when keyring fails", keyringErr: errUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keyring.MockInit()
			if tt.stored {
				require.NoError(t, keyring.Set(keyringService, keyringKeyPfx+testPhone, "session"))
			}
			if tt.keyringErr != nil {
				failKeyring(t, tt.keyringErr)
			}
			dir := t.TempDir()
			path := seedCookieFile(t, dir, "[]")
			c, err := NewClient(testPhone, dir, false)
			require.NoError(t, err)

			require.ErrorIs(t, c.ResetCookies(), tt.keyringErr)

			assert.NoFileExists(t, path)
			if tt.keyringErr == nil {
				_, err = keyring.Get(keyringService, keyringKeyPfx+testPhone)
				assert.ErrorIs(t, err, keyring.ErrNotFound)
			}
		})
	}
}

func TestResetCookies_ShouldIgnoreWorkingDirectoryWhenDataDirIsEmpty(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	path := seedCookieFile(t, dir, "[]")
	c, err := NewClient(testPhone, "", false)
	require.NoError(t, err)

	require.NoError(t, c.ResetCookies())

	assert.FileExists(t, path)
}

func TestCookieFileStore_ShouldKeepSessionWithoutKeyring(t *testing.T) {
	failKeyring(t, errors.New("keyring unavailable"))
	dir := t.TempDir()
	first, err := NewClient(testPhone, dir, true, WithCookieFile())
	require.NoError(t, err)
	stubAPI(first, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Add("Set-Cookie", "tr_session=s; Path=/")
	})
	require.NoError(t, first.refreshWebSession())

	for range 2 {
		restarted, err := NewClient(testPhone, dir, true, WithCookieFile())
		require.NoError(t, err)
		assert.Equal(t, map[string][]string{"tr_session": {"s"}}, sentCookies(restarted, testAccountPath))
	}
	entries, err := os.ReadDir(filepath.Dir(first.cookieFilePath()))
	require.NoError(t, err)
	require.Len(t, entries, 1, "temporary files must not remain")
}

func TestCookieFileStore_ShouldRestrictPermissionsWhenReplacingFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not use Unix file modes")
	}
	dir := t.TempDir()
	path := seedCookieFile(t, dir, `[{"n":"tr_session","v":"s","p":"/"}]`)
	require.NoError(t, os.Chmod(path, 0o644))
	c, err := NewClient(testPhone, dir, true, WithCookieFile())
	require.NoError(t, err)

	require.NoError(t, c.SaveCookies())

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestCookieFileStore_ShouldResetWithoutKeyring(t *testing.T) {
	failKeyring(t, errors.New("keyring unavailable"))
	dir := t.TempDir()
	path := seedCookieFile(t, dir, "[]")
	c, err := NewClient(testPhone, dir, false, WithCookieFile())
	require.NoError(t, err)

	require.NoError(t, c.ResetCookies())

	assert.NoFileExists(t, path)
}

func TestKeyringStore_ShouldDeleteFileOnlyAfterMigration(t *testing.T) {
	const content = `[{"n":"tr_session","v":"s","p":"/"}]`
	t.Run("should move file when keyring works", func(t *testing.T) {
		keyring.MockInit()
		dir := t.TempDir()
		path := seedCookieFile(t, dir, content)

		newSavingClient(t, dir)

		assert.NoFileExists(t, path)
		assert.True(t, hasSavedSession())
	})
	t.Run("should keep file when keyring fails", func(t *testing.T) {
		failKeyring(t, errors.New("keyring unavailable"))
		dir := t.TempDir()
		path := seedCookieFile(t, dir, content)

		c := newSavingClient(t, dir)

		assert.FileExists(t, path)
		require.ErrorContains(t, c.SaveCookies(), "--credential-store file")
	})
}

func TestKeyringStore_ShouldDeleteLeftoverFileWhenKeyringHasSession(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	first := newSavingClient(t, dir)
	first.httpClient.Jar.SetCookies(mustParseURL(defaultAPIHost), []*http.Cookie{{Name: "tr_session", Value: "keyring", Path: "/"}})
	require.NoError(t, first.SaveCookies())
	path := seedCookieFile(t, dir, `[{"n":"tr_session","v":"file","p":"/"}]`)

	c := newSavingClient(t, dir)
	stubAPI(c, (&authAPI{}).ServeHTTP)
	require.NoError(t, c.AuthenticateClient())

	assert.NoFileExists(t, path)
	assert.Equal(t, map[string][]string{"tr_session": {"keyring"}}, sentCookies(newSavingClient(t, dir), testAccountPath))
}
