// Package endpoint validates the public hub and WebSocket URLs used by the
// agent. Production endpoints must use TLS; plain HTTP/WS is accepted only for
// loopback development servers.
package endpoint

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// ValidateBaseURL validates the pairing API base URL and returns it without a
// trailing slash. Path prefixes are allowed; query and fragment are not.
func ValidateBaseURL(raw string) (string, error) {
	u, err := parse(raw)
	if err != nil {
		return "", err
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(scheme == "http" && isLoopbackHost(u.Hostname())) {
		return "", fmt.Errorf("pairing server must use https (plain http is allowed only for loopback)")
	}
	if u.User != nil {
		return "", fmt.Errorf("pairing server URL must not contain user info")
	}
	if u.RawQuery != "" || u.ForceQuery {
		return "", fmt.Errorf("pairing server URL must not contain a query")
	}
	if u.Fragment != "" {
		return "", fmt.Errorf("pairing server URL must not contain a fragment")
	}
	if u.Host == "" || u.Hostname() == "" {
		return "", fmt.Errorf("pairing server URL has no host")
	}
	u.Scheme = scheme
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u.String(), nil
}

// ValidateWSURL validates the WebSocket URL returned by the hub. It must use
// wss, except for loopback development where plain ws is allowed.
func ValidateWSURL(raw string) error {
	u, err := parse(raw)
	if err != nil {
		return err
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "wss" && !(scheme == "ws" && isLoopbackHost(u.Hostname())) {
		return fmt.Errorf("WebSocket URL must use wss (plain ws is allowed only for loopback)")
	}
	if u.User != nil {
		return fmt.Errorf("WebSocket URL must not contain user info")
	}
	if u.RawQuery != "" || u.ForceQuery {
		return fmt.Errorf("WebSocket URL must not contain a query")
	}
	if u.Fragment != "" {
		return fmt.Errorf("WebSocket URL must not contain a fragment")
	}
	if u.Host == "" || u.Hostname() == "" {
		return fmt.Errorf("WebSocket URL has no host")
	}
	return nil
}

// ValidateBrowserURL checks a page the user is asked to open. Query strings
// are allowed because verification_uri_complete may carry the code.
func ValidateBrowserURL(raw string) error {
	u, err := parse(raw)
	if err != nil {
		return err
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(scheme == "http" && isLoopbackHost(u.Hostname())) {
		return fmt.Errorf("verification URL must use https (plain http is allowed only for loopback)")
	}
	if u.User != nil {
		return fmt.Errorf("verification URL must not contain user info")
	}
	return nil
}

func parse(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("URL is empty")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("URL must include scheme and host")
	}
	return u, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
