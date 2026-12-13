// Package client provides a client for interacting with the Trade Republic API.
package client

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/rtfpessoa/clitr/internal/log"
	"go.uber.org/zap"
)

const (
	apiHostname    = "api.traderepublic.com"
	defaultAPIHost = "https://" + apiHostname
	cookiesHost    = "https://api.traderepublic.com/api/v1/auth/web"
	wsHost         = "wss://api.traderepublic.com"

	// Keyring constants for secure credential storage
	keyringService = "clitr"
	keyringKeyPfx  = "cookies."
)

var (
	ErrCookiesReset = errors.New("cookies reset")
)

// closeBody closes an io.ReadCloser, logging any error. Use with defer on response bodies.
func closeBody(body io.ReadCloser) {
	if err := body.Close(); err != nil {
		log.Error("failed to close response body", zap.Error(err))
	}
}

// Client represents a Trade Republic API client
type Client struct {
	phoneNo string
	pin     string // set only by WithPIN; otherwise login prompts for it

	httpClient *http.Client
	jar        *recordingJar
	ws         *websocket.Conn
	wsContext  context.Context
	wsCancel   context.CancelFunc

	processID               string
	v2DeviceInfo            string
	v2RequiresAuthenticator bool
	v2Deadline              time.Time
	webSessionTokenExpires  time.Time

	dataDir       string // data directory for cookie files and login state
	saveCookies   bool
	useCookieFile bool

	subscriptionIDCounter int
	subscriptions         map[string]Subscription
	previousResponses     map[string]string
	mu                    sync.Mutex

	recvChan chan Message

	// apiHost is the base URL for API requests (configurable for testing)
	apiHost string
	// wsHost is the WebSocket host URL (configurable for testing)
	wsHost string
	// stdinReader is the reader for stdin input (configurable for testing)
	stdinReader io.Reader
}

// Subscription represents a WebSocket subscription
type Subscription struct {
	ID      string
	Type    string
	Payload map[string]interface{}
}

// Message represents a received WebSocket message
type Message struct {
	SubscriptionID string
	Subscription   Subscription
	Payload        map[string]interface{}
	Error          error
}

// Option changes the defaults of a new Client.
type Option func(*Client)

// WithCookieFile stores the session in a plaintext file in the data directory
// instead of the system keyring.
func WithCookieFile() Option {
	return func(c *Client) { c.useCookieFile = true }
}

// WithPIN sets the login PIN, so that login does not prompt for it.
func WithPIN(pin string) Option {
	return func(c *Client) { c.pin = pin }
}

// NewClient creates a new Trade Republic API client
func NewClient(phoneNo string, dataDir string, saveCookies bool, options ...Option) (*Client, error) {
	jar, err := newRecordingJar()
	if err != nil {
		return nil, err
	}

	client := &Client{
		phoneNo:           phoneNo,
		httpClient:        &http.Client{Jar: jar, Timeout: 30 * time.Second},
		jar:               jar,
		subscriptions:     make(map[string]Subscription),
		previousResponses: make(map[string]string),
		saveCookies:       saveCookies,
		dataDir:           dataDir,
		recvChan:          make(chan Message, 100),
		apiHost:           defaultAPIHost,
		wsHost:            wsHost,
		stdinReader:       os.Stdin,
	}

	for _, option := range options {
		option(client)
	}

	// Try to load saved cookies if enabled
	if saveCookies {
		err := client.loadCookies()
		if err != nil {
			return nil, err
		}
	}

	return client, nil
}
