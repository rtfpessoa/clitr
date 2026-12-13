package client

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/url"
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

// resumeWebSession attempts to resume a session using saved cookies.
func (c *Client) resumeWebSession() bool {
	if !c.saveCookies {
		return false
	}

	parsedURL, _ := url.Parse(cookiesHost)
	cookies := c.httpClient.Jar.Cookies(parsedURL)
	if len(cookies) == 0 {
		return false
	}

	_, err := c.Settings()
	if err != nil {
		if errors.Is(err, ErrCookiesReset) {
			return false
		}
		log.Error("Failed to get settings", zap.Error(err))
		return false
	}
	return true
}
