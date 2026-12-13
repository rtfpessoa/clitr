package client

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/rtfpessoa/clitr/internal/json"
	"github.com/rtfpessoa/clitr/internal/log"
	"go.uber.org/zap"
)

const (
	webSessionLifetime = 290 * time.Second
	maxErrorBodyBytes  = 512
)

// setAPIHost replaces the API host in tests.
func (c *Client) setAPIHost(host string) {
	c.apiHost = host
}

// RefreshWebSession refreshes the web session token
func (c *Client) refreshWebSession() error {
	if time.Now().Before(c.webSessionTokenExpires) {
		return nil // Token still valid
	}

	req, err := http.NewRequest("GET", c.apiHost+"/api/v1/auth/web/session", nil)
	if err != nil {
		return fmt.Errorf("failed to create refresh request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", UserAgentHeaderValue)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("failed to refresh session: %w", err)
	}
	defer closeBody(resp.Body)

	if resp.StatusCode != http.StatusOK {
		return sessionResponseError(c, resp, "session refresh")
	}

	c.webSessionTokenExpires = time.Now().Add(webSessionLifetime)
	if err := c.SaveCookies(); err != nil {
		log.Warn("failed to save refreshed session cookies", zap.Error(err))
	}
	return nil
}

// errServerUnavailable marks failures that say nothing about the saved session.
var errServerUnavailable = errors.New("Trade Republic is unavailable")

func sessionResponseError(c *Client, resp *http.Response, action string) error {
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxV2ResponseBytes))
	if err != nil {
		log.Error("failed to read response body", zap.Error(err))
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || strings.Contains(string(body), "AUTHENTICATION_ERROR"):
		// The server's answer is final. Failing to delete the stored copy must not
		// prevent a new login.
		if err := c.ResetCookies(); err != nil {
			log.Warn("failed to delete expired session", zap.Error(err))
		}
		return ErrCookiesReset
	case resp.StatusCode == http.StatusTooManyRequests:
		return fmt.Errorf("%s failed: %w", action, newRateLimitError(resp))
	case resp.StatusCode >= http.StatusInternalServerError:
		return fmt.Errorf("%s failed with status %d: %w", action, resp.StatusCode, errServerUnavailable)
	default:
		return fmt.Errorf("%s failed with status %d: %s", action, resp.StatusCode, body[:min(len(body), maxErrorBodyBytes)])
	}
}

// isTemporary reports whether the saved session may still be valid after err.
func isTemporary(err error) bool {
	var requestErr *url.Error
	var rateLimitErr *RateLimitError
	return errors.Is(err, errServerUnavailable) || errors.As(err, &requestErr) || errors.As(err, &rateLimitErr)
}

// WebRequest makes an authenticated web request
func (c *Client) webRequest(method, path string) (*http.Response, error) {
	if err := c.refreshWebSession(); err != nil {
		return nil, err
	}

	req, err := http.NewRequest(method, c.apiHost+path, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("User-Agent", UserAgentHeaderValue)

	return c.httpClient.Do(req)
}

// Settings retrieves account settings
func (c *Client) Settings() (map[string]interface{}, error) {
	resp, err := c.webRequest("GET", "/api/v2/auth/account")
	if err != nil {
		return nil, fmt.Errorf("failed to get settings: %w", err)
	}
	defer closeBody(resp.Body)

	if resp.StatusCode != http.StatusOK {
		return nil, sessionResponseError(c, resp, "settings request")
	}

	var result map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("failed to decode settings: %w", err)
	}

	return result, nil
}
