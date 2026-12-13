package client

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rtfpessoa/clitr/internal/log"
	"go.uber.org/zap"
)

// AuthenticateClient resumes the saved session or logs in interactively.
func (c *Client) AuthenticateClient() error {
	err := c.resumeOrLogin()
	var rateLimitErr *RateLimitError
	if errors.As(err, &rateLimitErr) {
		if saveErr := c.saveLoginCooldown(rateLimitErr.RetryAfter); saveErr != nil {
			log.Warn("failed to save login cooldown", zap.Error(saveErr))
		}
	}
	return err
}

func (c *Client) resumeOrLogin() error {
	log.Info("Connecting to Trade Republic")
	resumed, err := c.resumeWebSession()
	if err != nil {
		return err
	}
	if resumed {
		log.Info("Resumed existing session from saved cookies")
		return nil
	}
	return c.loginInteractively()
}

func (c *Client) loginInteractively() error {
	if wait := c.remainingLoginCooldown(); wait > 0 {
		return fmt.Errorf("login blocked after a rate limit, try again in %s", wait.Round(time.Second))
	}
	log.Info("Initiating login")
	input := bufio.NewReader(c.stdinReader)
	pin := c.pin
	if pin == "" {
		var err error
		if pin, err = promptPIN(input); err != nil {
			return fmt.Errorf("login failed: %w", err)
		}
	}
	if err := c.jar.clear(); err != nil {
		return fmt.Errorf("login failed: %w", err)
	}
	challenge, err := c.InitiateWebLoginV2(c.phoneNo, pin)
	if err != nil {
		return fmt.Errorf("login failed: %w", err)
	}
	if err := finishInteractiveLogin(c, input, challenge); err != nil {
		return err
	}
	c.clearLoginCooldown()
	return nil
}

func finishInteractiveLogin(c *Client, input *bufio.Reader, challenge LoginChallenge) error {
	code := ""
	if challenge.RequiresAuthenticator {
		fmt.Print("Authenticator code: ")
		codeInput, err := input.ReadString('\n')
		if err != nil {
			return fmt.Errorf("failed to read authenticator code: %w", err)
		}
		code = strings.TrimSpace(codeInput)
	} else {
		fmt.Printf("Approve the login in your Trade Republic app (within %d seconds).\n", challenge.Countdown)
	}
	if err := c.CompleteWebLoginV2(context.Background(), code); err != nil {
		return fmt.Errorf("login approval failed: %w", err)
	}
	log.Info("Login successful")
	return nil
}
