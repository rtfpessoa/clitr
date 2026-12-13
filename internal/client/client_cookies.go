package client

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	stdjson "encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/rtfpessoa/clitr/internal/json"
	"github.com/rtfpessoa/clitr/internal/log"
	"github.com/zalando/go-keyring"
	"go.uber.org/zap"
)

// savedCookie contains only essential cookie fields to minimize storage size (compact format)
type savedCookie struct {
	Name     string    `json:"n"`
	Value    string    `json:"v"`
	Quoted   bool      `json:"q,omitempty"`
	Path     string    `json:"p,omitempty"`
	Domain   string    `json:"d,omitempty"`
	Expires  time.Time `json:"e,omitempty"`
	Secure   bool      `json:"s,omitempty"`
	HttpOnly bool      `json:"h,omitempty"`
	SameSite int       `json:"ss,omitempty"`
}

// ResetCookies removes the saved session from the system keyring and the cookie file.
// It attempts both so that one failure does not leave the other copy behind.
func (c *Client) ResetCookies() error {
	keyringErr := deleteKeyringCookies(c.phoneNo)
	if keyringErr != nil && c.useCookieFile {
		log.Warn("could not check the keyring for a saved session", zap.Error(keyringErr))
		keyringErr = nil
	}
	return errors.Join(keyringErr, deleteCookieFile(c))
}

func deleteKeyringCookies(phoneNo string) error {
	err := keyring.Delete(keyringService, keyringKeyPfx+phoneNo)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("failed to delete cookies from keyring: %w", err)
	}
	return nil
}

func deleteCookieFile(c *Client) error {
	if c.dataDir == "" {
		return nil
	}
	if err := os.Remove(c.cookieFilePath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to delete cookie file: %w", err)
	}
	return nil
}

func (c *Client) cookieFilePath() string {
	return filepath.Join(c.dataDir, "auth", fmt.Sprintf("cookies.%s.json", c.phoneNo))
}

// SaveCookies saves cookies to the configured credential store.
func (c *Client) SaveCookies() error {
	if !c.saveCookies {
		return nil
	}

	cookies := c.jar.snapshot()
	if len(cookies) == 0 {
		// No cookies to save - this is normal on first run
		return nil
	}

	if c.useCookieFile {
		return writeCookieFile(c.cookieFilePath(), cookies)
	}
	if err := saveKeyringCookies(c.phoneNo, cookies); err != nil {
		return err
	}
	// Do not leave a plaintext copy behind once the keyring has the session.
	return deleteCookieFile(c)
}

func saveKeyringCookies(phoneNo string, cookies []savedCookie) error {
	encoded, err := encodeCookies(cookies)
	if err != nil {
		return err
	}
	if err := keyring.Set(keyringService, keyringKeyPfx+phoneNo, encoded); err != nil {
		return fmt.Errorf("failed to save cookies to keyring (use --credential-store file if this system has none): %w", err)
	}
	return nil
}

// writeCookieFile replaces the file in one step so that an interrupted write
// cannot leave a truncated session.
func writeCookieFile(path string, cookies []savedCookie) (err error) {
	data, err := json.Marshal(cookies)
	if err != nil {
		return fmt.Errorf("failed to marshal cookies: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("failed to create auth directory: %w", err)
	}
	// os.CreateTemp creates the file with mode 0600.
	file, err := os.CreateTemp(dir, "cookies-*.tmp")
	if err != nil {
		return fmt.Errorf("failed to create cookie file: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(file.Name()))
		}
	}()
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return fmt.Errorf("failed to write cookie file: %w", err)
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return fmt.Errorf("failed to replace cookie file: %w", err)
	}
	return nil
}

func encodeCookies(cookies []savedCookie) (string, error) {
	jsonData, err := json.Marshal(cookies)
	if err != nil {
		return "", fmt.Errorf("failed to marshal cookies: %w", err)
	}

	// Compress with gzip to reduce size for keyring storage limits
	var compressed bytes.Buffer
	gzWriter := gzip.NewWriter(&compressed)
	if _, err := gzWriter.Write(jsonData); err != nil {
		return "", fmt.Errorf("failed to compress cookies: %w", err)
	}
	if err := gzWriter.Close(); err != nil {
		return "", fmt.Errorf("failed to finalize compression: %w", err)
	}
	return base64.StdEncoding.EncodeToString(compressed.Bytes()), nil
}

// loadCookies loads cookies from the configured store. The keyring store also
// moves an existing cookie file into the keyring.
func (c *Client) loadCookies() error {
	if c.useCookieFile {
		_, err := c.loadCookieFile()
		return err
	}

	keyringKey := keyringKeyPfx + c.phoneNo

	// Try keyring first
	data, err := keyring.Get(keyringService, keyringKey)
	if err == nil {
		// Found in keyring - decompress and parse
		jsonData, decompressErr := decompressCookieData(data)
		if decompressErr != nil {
			log.Debug("failed to decompress keyring data, trying as plain JSON", zap.Error(decompressErr))
			// Try as plain JSON (old format)
			jsonData = []byte(data)
		}
		return c.parseCookiesIntoJar(jsonData)
	}
	if !errors.Is(err, keyring.ErrNotFound) {
		// Keyring error (not just "not found") - log and continue to legacy fallback
		log.Debug("failed to load from keyring, trying legacy file", zap.Error(err))
	}
	return c.loadLegacyCookies()
}

func (c *Client) loadLegacyCookies() error {
	found, err := c.loadCookieFile()
	if err != nil {
		return err
	}
	if found {
		migrateLegacyCookies(c)
	}
	return nil
}

func (c *Client) loadCookieFile() (bool, error) {
	data, err := readCookieFile(c.cookieFilePath())
	if err != nil || data == nil {
		return false, err
	}
	if err := c.parseCookiesIntoJar(data); err != nil {
		return false, fmt.Errorf("failed to parse cookie file: %w", err)
	}
	return true, nil
}

func readCookieFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read cookie file: %w", err)
	}
	return data, nil
}

func migrateLegacyCookies(c *Client) {
	// SaveCookies does nothing when the file had no usable cookies, so delete the
	// file here too.
	err := c.SaveCookies()
	if err == nil {
		err = deleteCookieFile(c)
	}
	if err != nil {
		log.Warn("failed to move cookie file to keyring", zap.Error(err))
		return
	}
	if len(c.jar.snapshot()) == 0 {
		log.Info("removed legacy cookie file without usable cookies")
		return
	}
	log.Info("migrated cookies from file to system keyring")
}

// decompressCookieData decodes base64 and decompresses gzip data
func decompressCookieData(encoded string) ([]byte, error) {
	compressed, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("failed to decode base64: %w", err)
	}

	gzReader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, fmt.Errorf("failed to create gzip reader: %w", err)
	}
	defer func() { _ = gzReader.Close() }()

	decompressed, err := io.ReadAll(gzReader)
	if err != nil {
		return nil, fmt.Errorf("failed to decompress: %w", err)
	}

	return decompressed, nil
}

// parseCookiesIntoJar parses cookie JSON data and sets cookies in the HTTP client jar
func (c *Client) parseCookiesIntoJar(data []byte) error {
	var cookieList []savedCookie
	if err := stdjson.Unmarshal(data, &cookieList); err != nil {
		return fmt.Errorf("failed to unmarshal cookies: %w", err)
	}

	if len(cookieList) == 0 {
		return nil
	}

	parsedURL, err := url.Parse(cookiesHost)
	if err != nil {
		return fmt.Errorf("failed to parse URL: %w", err)
	}

	var cookies []*http.Cookie
	for _, sc := range cookieList {
		if sc.Path == "" {
			// Older versions did not save the scope. Guessing it would leave a stale
			// copy next to the cookie the server sets on refresh.
			log.Debug("ignoring saved cookie without a path", zap.String("cookie", sc.Name))
			continue
		}
		cookies = append(cookies, &http.Cookie{
			Name:     sc.Name,
			Value:    sc.Value,
			Quoted:   sc.Quoted,
			Path:     sc.Path,
			Domain:   sc.Domain,
			Expires:  sc.Expires,
			Secure:   sc.Secure,
			HttpOnly: sc.HttpOnly,
			SameSite: http.SameSite(sc.SameSite),
		})
	}

	c.httpClient.Jar.SetCookies(parsedURL, cookies)
	return nil
}
