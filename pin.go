package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/rtfpessoa/clitr/internal/log"
	"github.com/rtfpessoa/clitr/internal/utils"
	"go.uber.org/zap"
)

const (
	maxPINFileBytes    = 64
	groupAndOthersRead = 0o044
)

// readPINFile returns the PIN stored in path. Errors never include the content.
func readPINFile(path string) (pin string, err error) {
	resolved, err := utils.ResolvePath(path)
	if err != nil {
		return "", fmt.Errorf("failed to resolve PIN file: %w", err)
	}
	file, err := os.Open(resolved)
	if err != nil {
		return "", fmt.Errorf("failed to open PIN file: %w", err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()

	info, err := file.Stat()
	if err != nil {
		return "", fmt.Errorf("failed to inspect PIN file: %w", err)
	}
	if readableByOthers(info) {
		log.Warn("PIN file is readable by other users, restrict it with chmod 600", zap.String("path", resolved))
	}
	data, err := io.ReadAll(io.LimitReader(file, maxPINFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("failed to read PIN file: %w", err)
	}
	return parsePIN(data)
}

// readableByOthers ignores pipes and Windows, where these mode bits say nothing
// about who can read the PIN.
func readableByOthers(info os.FileInfo) bool {
	return runtime.GOOS != "windows" && info.Mode().IsRegular() && info.Mode().Perm()&groupAndOthersRead != 0
}

func parsePIN(data []byte) (string, error) {
	pin := strings.TrimSpace(string(data))
	if pin == "" {
		return "", errors.New("PIN file is empty")
	}
	isNotDigit := func(r rune) bool { return r < '0' || r > '9' }
	if len(data) > maxPINFileBytes || strings.ContainsFunc(pin, isNotDigit) {
		return "", errors.New("PIN file must contain only the PIN digits")
	}
	return pin, nil
}
