package client

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

const testPhone = "+1234567890"

func writeCookieFile(t *testing.T, dataDir, content string) string {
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
			path := writeCookieFile(t, dir, "[]")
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
	path := writeCookieFile(t, dir, "[]")
	c, err := NewClient(testPhone, "", false)
	require.NoError(t, err)

	require.NoError(t, c.ResetCookies())

	assert.FileExists(t, path)
}
