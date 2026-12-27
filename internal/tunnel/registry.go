// Package tunnel serves streams opened by the MyUD hub and forwards them to
// the target addresses received over the agent's control stream.
package tunnel

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"

	"github.com/MyUD-ru/agent/internal/protocol"
)

const maxTargets = 4096

// Registry holds the current target list. Updates replace the whole list
// atomically; existing data streams keep using the target they already dialed.
type Registry struct {
	mu      sync.RWMutex
	targets map[string]protocol.Target
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{targets: make(map[string]protocol.Target)}
}

// Update validates every target and then atomically replaces the list. Any
// invalid target rejects the whole update, including its address host:port.
// Addresses may be any IPv4, IPv6 or hostname, not only localhost.
func (r *Registry) Update(targets []protocol.Target) error {
	if len(targets) > maxTargets {
		return fmt.Errorf("target count exceeds %d", maxTargets)
	}
	next := make(map[string]protocol.Target, len(targets))
	for _, target := range targets {
		target.ID = strings.TrimSpace(target.ID)
		target.Name = strings.TrimSpace(target.Name)
		target.Address = strings.TrimSpace(target.Address)
		if target.ID == "" {
			return fmt.Errorf("target id is empty")
		}
		if len(target.ID) > 256 || len(target.Address) > 512 {
			return errors.New("target id or address is too long")
		}
		if _, exists := next[target.ID]; exists {
			return fmt.Errorf("duplicate target id %q", target.ID)
		}
		normalized, err := validateAddress(target.Address)
		if err != nil {
			return fmt.Errorf("target %q: %w", target.ID, err)
		}
		target.Address = normalized
		next[target.ID] = target
	}
	r.mu.Lock()
	r.targets = next
	r.mu.Unlock()
	return nil
}

// Lookup returns a target by id.
func (r *Registry) Lookup(id string) (protocol.Target, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	target, ok := r.targets[id]
	return target, ok
}

// Len returns the number of configured targets.
func (r *Registry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.targets)
}

func validateAddress(address string) (string, error) {
	if address == "" {
		return "", errors.New("address is empty")
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", fmt.Errorf("address must be host:port: %w", err)
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return "", errors.New("address host is empty")
	}
	if strings.ContainsAny(host, "/\\@?# \t\r\n\x00") {
		return "", errors.New("address host contains invalid characters")
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return "", errors.New("address port must be between 1 and 65535")
	}
	return net.JoinHostPort(host, strconv.Itoa(number)), nil
}
