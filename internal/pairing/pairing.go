// Package pairing implements the short-lived HTTPS device-pairing flow. The
// agent never opens its long-lived tunnel before the user approves the code in
// the MyUD cabinet.
package pairing

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/MyUD-ru/agent/internal/endpoint"
	"github.com/MyUD-ru/agent/internal/protocol"
)

var (
	// ErrDenied means the user declined the pairing request.
	ErrDenied = errors.New("pairing was denied")
	// ErrExpired means the pairing code is no longer valid.
	ErrExpired = errors.New("pairing expired")
)

const (
	defaultPollInterval = 5 * time.Second
	defaultExpiresIn    = 10 * time.Minute
	maxPairingLifetime  = 24 * time.Hour
	pairRequestTimeout  = 30 * time.Second
	maxResponseBytes    = 64 << 10
)

// Prompt is shown to the user while the agent waits for approval. The device
// code is deliberately absent: it must never be printed.
type Prompt struct {
	UserCode                string
	VerificationURI         string
	VerificationURIComplete string
	ExpiresIn               time.Duration
}

// Options controls one Link call.
type Options struct {
	Name     string
	Platform string
	Arch     string
	Version  string
	OnPrompt func(Prompt)
}

// Result is the approved pairing identity. Token is a secret and must only be
// persisted with restrictive permissions.
type Result struct {
	Token   string
	AgentID string
	WSURL   string
}

// Client talks to the hub's pairing endpoints.
type Client struct {
	baseURL    string
	httpClient *http.Client
	userAgent  string
	sleep      func(context.Context, time.Duration) error
}

// New validates the hub base URL and builds a pairing client. The HTTP client
// follows no redirects so the device code cannot be forwarded to another host.
func New(baseURL string, httpClient *http.Client, userAgent string) (*Client, error) {
	normalized, err := endpoint.ValidateBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	if httpClient == nil {
		httpClient = defaultHTTPClient()
	} else {
		clone := *httpClient
		httpClient = &clone
	}
	httpClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	if strings.TrimSpace(userAgent) == "" {
		userAgent = "myud"
	}
	return &Client{
		baseURL:    normalized,
		httpClient: httpClient,
		userAgent:  userAgent,
		sleep:      sleepContext,
	}, nil
}

// BaseURL returns the normalized pairing server URL.
func (c *Client) BaseURL() string {
	return c.baseURL
}

// Link starts device pairing, calls OnPrompt, and polls until the user approves
// or rejects the code. Only short HTTPS requests happen until approval.
func (c *Client) Link(ctx context.Context, opts Options) (*Result, error) {
	name := strings.TrimSpace(opts.Name)
	if name == "" {
		return nil, fmt.Errorf("agent name is required")
	}
	var started protocol.PairStartResponse
	if err := c.doJSON(ctx, protocol.PairStartPath, protocol.PairStartRequest{
		Name:     name,
		Platform: opts.Platform,
		Arch:     opts.Arch,
		Version:  opts.Version,
	}, &started); err != nil {
		return nil, err
	}
	if started.DeviceCode == "" || started.UserCode == "" || started.VerificationURI == "" {
		return nil, fmt.Errorf("pairing response is missing device code, user code or verification URL")
	}
	if err := endpoint.ValidateBrowserURL(started.VerificationURI); err != nil {
		return nil, fmt.Errorf("pairing returned invalid verification URL: %w", err)
	}
	if started.VerificationURIComplete != "" {
		if err := endpoint.ValidateBrowserURL(started.VerificationURIComplete); err != nil {
			return nil, fmt.Errorf("pairing returned invalid complete verification URL: %w", err)
		}
	}
	expiresIn := defaultExpiresIn
	if started.ExpiresIn > 0 {
		expiresIn = pairingDuration(started.ExpiresIn)
	}
	interval := defaultPollInterval
	if started.Interval > 0 {
		interval = pairingDuration(started.Interval)
	}
	pollCtx, stopPolling := context.WithTimeout(ctx, expiresIn)
	defer stopPolling()
	if opts.OnPrompt != nil {
		opts.OnPrompt(Prompt{
			UserCode:                started.UserCode,
			VerificationURI:         started.VerificationURI,
			VerificationURIComplete: started.VerificationURIComplete,
			ExpiresIn:               expiresIn,
		})
	}

	for {
		if err := c.sleep(pollCtx, interval); err != nil {
			return nil, pollError(ctx, pollCtx, err)
		}

		var polled protocol.PairPollResponse
		err := c.doJSON(pollCtx, protocol.PairPollPath, protocol.PairPollRequest{
			DeviceCode: started.DeviceCode,
		}, &polled)
		if err != nil || pollCtx.Err() != nil {
			return nil, pollError(ctx, pollCtx, err)
		}
		switch polled.Status {
		case protocol.StatusPending:
			continue
		case protocol.StatusSlowDown:
			interval = max(interval+5*time.Second, pairingDuration(polled.Interval))
		case protocol.StatusApproved:
			if polled.Token == "" || polled.WSURL == "" {
				return nil, fmt.Errorf("approved pairing is missing token or ws_url")
			}
			if err := endpoint.ValidateWSURL(polled.WSURL); err != nil {
				return nil, fmt.Errorf("pairing returned invalid ws_url: %w", err)
			}
			return &Result{
				Token:   polled.Token,
				AgentID: polled.AgentID,
				WSURL:   polled.WSURL,
			}, nil
		case protocol.StatusDenied:
			return nil, ErrDenied
		case protocol.StatusExpired:
			return nil, ErrExpired
		default:
			return nil, fmt.Errorf("unknown pairing status %q", polled.Status)
		}
	}
}

// Status reports whether token still belongs to a linked agent. A 401/403
// response means the agent was detached; other errors are returned to the
// caller so uninstall can refuse to guess about a remote state.
func (c *Client) Status(ctx context.Context, token string) (bool, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return false, errors.New("agent token is empty")
	}
	ctx, cancel := context.WithTimeout(ctx, pairRequestTimeout)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+protocol.PairStatusPath, nil)
	if err != nil {
		return false, fmt.Errorf("build %s request: %w", protocol.PairStatusPath, err)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("User-Agent", c.userAgent)

	response, err := c.httpClient.Do(request)
	if err != nil {
		return false, fmt.Errorf("request %s: %w", protocol.PairStatusPath, err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return false, nil
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return false, fmt.Errorf("request %s returned HTTP %d", protocol.PairStatusPath, response.StatusCode)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxResponseBytes))
	return true, nil
}

func pairingDuration(seconds int) time.Duration {
	return time.Duration(min(max(seconds, 0), int(maxPairingLifetime/time.Second))) * time.Second
}

func pollError(parent, polling context.Context, err error) error {
	if parent.Err() != nil {
		return parent.Err()
	}
	if polling.Err() != nil {
		return ErrExpired
	}
	return err
}

func (c *Client) doJSON(ctx context.Context, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, pairRequestTimeout)
	defer cancel()
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("encode %s request: %w", path, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build %s request: %w", path, err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("request %s: %w", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("request %s returned HTTP %d", path, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read %s response: %w", path, err)
	}
	if len(data) > maxResponseBytes {
		return fmt.Errorf("%s response exceeds %d bytes", path, maxResponseBytes)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode %s response: %w", path, err)
	}
	return nil
}

func defaultHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   10 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 15 * time.Second,
		},
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
