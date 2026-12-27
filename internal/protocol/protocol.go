// Package protocol defines the wire contract shared by MyUD Agent and the
// MyUD hub.
//
// The agent never listens for inbound connections. It pairs itself over
// HTTPS, opens a WebSocket to the hub, carries a yamux session over that
// WebSocket, and receives its target list over the session's control stream.
package protocol

const (
	// Version is the version of the agent wire protocol.
	Version = 1

	// PairStartPath, PairPollPath and PairStatusPath are the JSON endpoints
	// used for device pairing and checking whether the pairing is still active.
	// They are served by MyUD under the configured base URL.
	PairStartPath  = "/agent/pair/start"
	PairPollPath   = "/agent/pair/poll"
	PairStatusPath = "/agent/pair/status"

	// Pair statuses returned by the poll endpoint.
	StatusPending  = "pending"
	StatusApproved = "approved"
	StatusDenied   = "denied"
	StatusExpired  = "expired"
	StatusSlowDown = "slow_down"

	// Control message types.
	TypeHello     = "hello"
	TypeConfig    = "config"
	TypeConfigAck = "config_ack"
	TypeOpen      = "open"
)

// PairStartRequest is sent by the agent to begin device pairing.
type PairStartRequest struct {
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Arch     string `json:"arch"`
	Version  string `json:"version"`
}

// PairStartResponse is returned by the hub after a pairing request.
type PairStartResponse struct {
	// DeviceCode is a secret used only by the agent when polling.
	DeviceCode string `json:"device_code"`
	// UserCode is shown to the user and entered in the MyUD cabinet.
	UserCode string `json:"user_code"`
	// VerificationURI is the page where the user signs in and enters UserCode.
	VerificationURI string `json:"verification_uri"`
	// VerificationURIComplete optionally contains the code in the URL.
	VerificationURIComplete string `json:"verification_uri_complete,omitempty"`
	// ExpiresIn is the pairing lifetime in seconds.
	ExpiresIn int `json:"expires_in"`
	// Interval is the minimum recommended poll interval in seconds.
	Interval int `json:"interval"`
}

// PairPollRequest is sent by the agent to check whether a pairing was approved.
type PairPollRequest struct {
	DeviceCode string `json:"device_code"`
}

// PairPollResponse is returned by the poll endpoint.
type PairPollResponse struct {
	Status   string `json:"status"`
	Token    string `json:"token,omitempty"`
	AgentID  string `json:"agent_id,omitempty"`
	WSURL    string `json:"ws_url,omitempty"`
	Interval int    `json:"interval,omitempty"`
}

// Hello is the first message the agent sends on the control stream.
type Hello struct {
	Type     string `json:"type"`
	Protocol int    `json:"protocol"`
	Version  string `json:"version"`
	Platform string `json:"platform"`
	Arch     string `json:"arch"`
}

// Config replaces the agent's complete target list. The hub sends it over the
// control stream after the WebSocket is authenticated and may send updated
// revisions at any time.
type Config struct {
	Type     string   `json:"type"`
	Revision uint64   `json:"revision"`
	Targets  []Target `json:"targets"`
}

// Target describes one TCP endpoint reachable from the agent. Address must be
// host:port and may be any IPv4, IPv6 or hostname, not only localhost.
type Target struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Address string `json:"address"`
}

// ConfigAck tells the hub that a config revision was validated and installed.
// The hub must not route requests to targets from that revision until it
// receives the matching acknowledgement.
type ConfigAck struct {
	Type     string `json:"type"`
	Revision uint64 `json:"revision"`
}

// Open is the first JSON line on every data stream opened by the hub. Raw
// bytes for the target follow the newline. If the target is unknown or cannot
// be dialed, the agent closes the stream without writing a response header.
type Open struct {
	Type     string `json:"type"`
	TargetID string `json:"target_id"`
}
