package tunnel

import (
	"fmt"
	"testing"

	"github.com/MyUD-ru/agent/internal/protocol"
)

func TestRegistryAcceptsAnyHost(t *testing.T) {
	t.Parallel()
	addresses := []string{
		"127.0.0.1:8080",
		"192.168.1.10:8123",
		"10.0.0.5:22",
		"203.0.113.10:443",
		"[2001:db8::1]:8080",
		"example.org:9000",
		"host:1",
		"host:65535",
	}
	targets := make([]protocol.Target, 0, len(addresses))
	for i, address := range addresses {
		targets = append(targets, protocol.Target{
			ID:      fmt.Sprintf("t%d", i),
			Address: address,
		})
	}
	reg := NewRegistry()
	if err := reg.Update(targets); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if reg.Len() != len(addresses) {
		t.Fatalf("Len = %d, want %d", reg.Len(), len(addresses))
	}
	for _, target := range targets {
		got, ok := reg.Lookup(target.ID)
		if !ok {
			t.Fatalf("Lookup(%q) not found", target.ID)
		}
		if got.Address != target.Address {
			t.Fatalf("Lookup(%q).Address = %q, want %q", target.ID, got.Address, target.Address)
		}
	}
}

func TestRegistryRejectsInvalidUpdateAtomically(t *testing.T) {
	t.Parallel()
	invalid := []struct {
		name    string
		targets []protocol.Target
	}{
		{name: "empty id", targets: []protocol.Target{{ID: "", Address: "127.0.0.1:80"}}},
		{name: "duplicate id", targets: []protocol.Target{
			{ID: "dup", Address: "127.0.0.1:80"},
			{ID: "dup", Address: "127.0.0.1:81"},
		}},
		{name: "missing port", targets: []protocol.Target{{ID: "bad", Address: "127.0.0.1"}}},
		{name: "empty host", targets: []protocol.Target{{ID: "bad", Address: ":8080"}}},
		{name: "port zero", targets: []protocol.Target{{ID: "bad", Address: "127.0.0.1:0"}}},
		{name: "port too big", targets: []protocol.Target{{ID: "bad", Address: "127.0.0.1:65536"}}},
		{name: "non numeric port", targets: []protocol.Target{{ID: "bad", Address: "127.0.0.1:http"}}},
		{name: "scheme in address", targets: []protocol.Target{{ID: "bad", Address: "http://127.0.0.1:80"}}},
		{name: "empty address", targets: []protocol.Target{{ID: "bad", Address: ""}}},
		{name: "NUL in host", targets: []protocol.Target{{ID: "bad", Address: "host\x00:80"}}},
	}
	for _, tt := range invalid {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			reg := NewRegistry()
			if err := reg.Update([]protocol.Target{{ID: "good", Address: "127.0.0.1:8080"}}); err != nil {
				t.Fatalf("initial Update: %v", err)
			}
			if err := reg.Update(tt.targets); err == nil {
				t.Fatalf("Update(%+v) = nil, want error", tt.targets)
			}
			if target, ok := reg.Lookup("good"); !ok || target.Address != "127.0.0.1:8080" {
				t.Fatalf("previous target was lost: %+v, %v", target, ok)
			}
			if reg.Len() != 1 {
				t.Fatalf("Len = %d, want 1", reg.Len())
			}
		})
	}
}

func TestRegistryReplacesAndClears(t *testing.T) {
	t.Parallel()
	reg := NewRegistry()
	if err := reg.Update([]protocol.Target{
		{ID: "a", Address: "127.0.0.1:80"},
		{ID: "b", Address: "192.168.1.2:81"},
	}); err != nil {
		t.Fatalf("Update two: %v", err)
	}
	if err := reg.Update([]protocol.Target{{ID: "c", Address: "10.0.0.1:82"}}); err != nil {
		t.Fatalf("Update one: %v", err)
	}
	if _, ok := reg.Lookup("a"); ok {
		t.Fatal("old target a survived replacement")
	}
	if _, ok := reg.Lookup("b"); ok {
		t.Fatal("old target b survived replacement")
	}
	if _, ok := reg.Lookup("c"); !ok {
		t.Fatal("new target c missing")
	}
	if err := reg.Update(nil); err != nil {
		t.Fatalf("clear Update: %v", err)
	}
	if reg.Len() != 0 {
		t.Fatalf("Len = %d after clear, want 0", reg.Len())
	}
}
