package client

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/rtfpessoa/clitr/internal/log"
	"go.uber.org/zap"
)

// UserAgentHeaderValue is the User-Agent header sent to Trade Republic's API.
const UserAgentHeaderValue = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36"

// SetStdinReader replaces the source of interactive input. Pass a *bufio.Reader
// to share input that the caller has already buffered.
func (c *Client) SetStdinReader(reader io.Reader) {
	c.stdinReader = reader
}

func promptPIN(reader *bufio.Reader) (string, error) {
	fmt.Print("PIN (4 digits): ")
	pin, err := reader.ReadString('\n')
	if err != nil {
		return "", fmt.Errorf("failed to read PIN: %w", err)
	}
	return strings.TrimSpace(pin), nil
}

// resumeWebSession reports whether the saved session works. It returns an error
// only when the session could not be checked and may still be valid.
func (c *Client) resumeWebSession() (bool, error) {
	if !c.saveCookies || len(c.jar.snapshot()) == 0 {
		return false, nil
	}

	_, err := c.Settings()
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, ErrCookiesReset):
		log.Info("Saved session expired")
		return false, nil
	case isTemporary(err):
		return false, fmt.Errorf("could not check saved session: %w", err)
	default:
		log.Warn("Saved session was rejected, logging in again", zap.Error(err))
		return false, nil
	}
}
