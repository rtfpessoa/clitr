package main

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadPINFile(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
		wantErr string
	}{
		{name: "should read PIN", content: "1234", want: "1234"},
		{name: "should ignore trailing newline", content: "1234\r\n", want: "1234"},
		{name: "should reject empty file", content: " \n", wantErr: "PIN file is empty"},
		{name: "should reject env syntax", content: "PIN=9876", wantErr: "only the PIN digits"},
		{name: "should reject extra lines", content: "9876\n5432", wantErr: "only the PIN digits"},
		{name: "should reject long file", content: strings.Repeat("9876", maxPINFileBytes), wantErr: "only the PIN digits"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "pin")
			require.NoError(t, os.WriteFile(path, []byte(tt.content), 0o600))

			pin, err := readPINFile(path)

			assert.Equal(t, tt.want, pin)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
			assert.NotContains(t, err.Error(), "9876", "errors must not contain the PIN")
		})
	}
}

func TestReadPINFile_ShouldFailWhenPathIsNotReadable(t *testing.T) {
	dir := t.TempDir()
	for name, path := range map[string]string{"missing": filepath.Join(dir, "missing"), "directory": dir} {
		t.Run(name, func(t *testing.T) {
			_, err := readPINFile(path)
			require.ErrorContains(t, err, "PIN file")
		})
	}
}

func TestReadableByOthers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not use Unix file modes")
	}
	path := filepath.Join(t.TempDir(), "pin")
	require.NoError(t, os.WriteFile(path, []byte("1234"), 0o600))
	for mode, want := range map[os.FileMode]bool{0o600: false, 0o640: true, 0o604: true} {
		t.Run(mode.String(), func(t *testing.T) {
			require.NoError(t, os.Chmod(path, mode))
			info, err := os.Stat(path)
			require.NoError(t, err)
			assert.Equal(t, want, readableByOthers(info))
		})
	}
}

func TestRunFetch_ShouldKeepDataWhenPINFileIsInvalid(t *testing.T) {
	eventsDir := t.TempDir()

	err := runFetch(t.Context(), &fetchConfig{
		rootConfig:      &rootConfig{eventsDir: eventsDir},
		credentialStore: credentialStoreKeyring,
		pinFile:         filepath.Join(t.TempDir(), "missing"),
		reset:           true,
	}, strings.NewReader("+1234567890\n1234\n"))

	require.ErrorContains(t, err, "failed to open PIN file")
	assert.DirExists(t, eventsDir)
}

func TestFetchCmd_ShouldRejectEmptyPINFilePath(t *testing.T) {
	eventsDir := t.TempDir()
	cmd := NewFetchCmd(&rootConfig{eventsDir: eventsDir})
	cmd.SetArgs([]string{"--phone", "+1234567890", "--reset-data", "--pin-file", ""})
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)

	err := cmd.ExecuteContext(t.Context())

	require.ErrorContains(t, err, "--pin-file cannot be empty")
	assert.DirExists(t, eventsDir)
}
