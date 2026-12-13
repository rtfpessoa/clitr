package client

import (
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

type cookieKey struct {
	name   string
	domain string
	path   string
}

// recordingJar remembers the attributes of the cookies it receives.
// net/http/cookiejar returns only names and values. Without the original scope,
// a restored cookie is sent to the wrong paths and duplicates its refreshed copy.
type recordingJar struct {
	mu      sync.Mutex
	jar     http.CookieJar
	cookies map[cookieKey]savedCookie
}

func newRecordingJar() (*recordingJar, error) {
	j := &recordingJar{}
	if err := j.clear(); err != nil {
		return nil, err
	}
	return j, nil
}

func (j *recordingJar) clear() error {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return fmt.Errorf("failed to create cookie jar: %w", err)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.jar = jar
	j.cookies = make(map[cookieKey]savedCookie)
	return nil
}

// Cookies implements http.CookieJar.
func (j *recordingJar) Cookies(u *url.URL) []*http.Cookie {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.jar.Cookies(u)
}

// SetCookies implements http.CookieJar.
func (j *recordingJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.jar.SetCookies(u, cookies)
	now := time.Now()
	for _, cookie := range cookies {
		j.record(u, cookie, now)
	}
}

func (j *recordingJar) record(u *url.URL, cookie *http.Cookie, now time.Time) {
	if cookie.Domain == "" && u.Hostname() != apiHostname {
		// Restoring this cookie would send it to the API instead of its own host.
		return
	}
	saved := savedCookie{
		Name:     cookie.Name,
		Value:    cookie.Value,
		Quoted:   cookie.Quoted,
		Path:     cookiePath(u, cookie),
		Domain:   strings.ToLower(strings.TrimPrefix(cookie.Domain, ".")),
		Expires:  cookie.Expires,
		Secure:   cookie.Secure,
		HttpOnly: cookie.HttpOnly,
		SameSite: int(cookie.SameSite),
	}
	if cookie.MaxAge > 0 {
		saved.Expires = now.Add(time.Duration(cookie.MaxAge) * time.Second)
	}
	key := cookieKey{name: saved.Name, domain: saved.Domain, path: saved.Path}
	if cookie.MaxAge < 0 || saved.expired(now) {
		delete(j.cookies, key)
		return
	}
	j.cookies[key] = saved
}

// snapshot returns the unexpired cookies in a stable order.
func (j *recordingJar) snapshot() []savedCookie {
	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now()
	cookies := make([]savedCookie, 0, len(j.cookies))
	for _, cookie := range j.cookies {
		if !cookie.expired(now) {
			cookies = append(cookies, cookie)
		}
	}
	sort.Slice(cookies, func(a, b int) bool {
		left, right := cookies[a], cookies[b]
		if left.Name != right.Name {
			return left.Name < right.Name
		}
		if left.Domain != right.Domain {
			return left.Domain < right.Domain
		}
		return left.Path < right.Path
	})
	return cookies
}

func (c savedCookie) expired(now time.Time) bool {
	return !c.Expires.IsZero() && !c.Expires.After(now)
}

// cookiePath applies the RFC 6265 default when a cookie has no valid path.
func cookiePath(u *url.URL, cookie *http.Cookie) string {
	if strings.HasPrefix(cookie.Path, "/") {
		return cookie.Path
	}
	if lastSlash := strings.LastIndex(u.Path, "/"); lastSlash > 0 {
		return u.Path[:lastSlash]
	}
	return "/"
}
