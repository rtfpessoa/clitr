package client

import (
	stdjson "encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/rtfpessoa/clitr/internal/log"
	"go.uber.org/zap"
)

const (
	defaultLoginCooldown = 10 * time.Minute
	// maxLoginCooldown keeps a bad header or state file from blocking logins for good.
	maxLoginCooldown = 24 * time.Hour
)

// RateLimitError reports that Trade Republic answered with HTTP 429.
type RateLimitError struct {
	RetryAfter time.Duration
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("rate limited by Trade Republic (HTTP 429), retry in %s", e.RetryAfter.Round(time.Second))
}

func newRateLimitError(resp *http.Response) *RateLimitError {
	return &RateLimitError{RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())}
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	var wait time.Duration
	if seconds, err := strconv.Atoi(value); err == nil {
		wait = time.Duration(min(seconds, int(maxLoginCooldown/time.Second))) * time.Second
	} else if when, err := http.ParseTime(value); err == nil {
		wait = when.Sub(now)
	}
	if wait <= 0 {
		return defaultLoginCooldown
	}
	return min(wait, maxLoginCooldown)
}

// loginCooldown stores when the next login may start, so that separate runs
// do not keep hitting a rate limited endpoint.
type loginCooldown struct {
	RetryAt time.Time `json:"retryAt"`
}

func (c *Client) cooldownPath() string {
	return filepath.Join(c.dataDir, "auth", "ratelimit.json")
}

func (c *Client) saveLoginCooldown(wait time.Duration) error {
	if c.dataDir == "" {
		return nil
	}
	data, err := stdjson.Marshal(loginCooldown{RetryAt: time.Now().Add(wait)})
	if err != nil {
		return fmt.Errorf("failed to encode login cooldown: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(c.cooldownPath()), 0o700); err != nil {
		return fmt.Errorf("failed to create auth directory: %w", err)
	}
	if err := os.WriteFile(c.cooldownPath(), data, 0o600); err != nil {
		return fmt.Errorf("failed to save login cooldown: %w", err)
	}
	return nil
}

func (c *Client) remainingLoginCooldown() time.Duration {
	if c.dataDir == "" {
		return 0
	}
	data, err := os.ReadFile(c.cooldownPath())
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	var cooldown loginCooldown
	if err == nil {
		err = stdjson.Unmarshal(data, &cooldown)
	}
	wait := time.Until(cooldown.RetryAt)
	if err == nil && wait > maxLoginCooldown {
		err = fmt.Errorf("retry time %s is too far ahead", cooldown.RetryAt.Format(time.RFC3339))
	}
	if err != nil {
		log.Warn("ignoring invalid login cooldown", zap.Error(err))
		return 0
	}
	return max(0, wait)
}

func (c *Client) clearLoginCooldown() {
	if c.dataDir == "" {
		return
	}
	if err := os.Remove(c.cooldownPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Warn("failed to remove login cooldown", zap.Error(err))
	}
}
