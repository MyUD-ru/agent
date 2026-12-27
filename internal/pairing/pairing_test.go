package pairing

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MyUD-ru/agent/internal/protocol"
)

func TestLinkApproves(t *testing.T) {
	t.Parallel()
	var baseURL string
	var polls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc(protocol.PairStartPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("start method = %s, want POST", r.Method)
		}
		var req protocol.PairStartRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode start request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if req.Name != "home-server" || req.Platform != "linux" || req.Arch != "amd64" || req.Version != "0.1.0" {
			t.Errorf("start request = %+v", req)
		}
		writeTestJSON(t, w, protocol.PairStartResponse{
			DeviceCode:              "device-secret",
			UserCode:                "ABCD-EFGH",
			VerificationURI:         baseURL + "/agent/link",
			VerificationURIComplete: baseURL + "/agent/link?code=ABCD-EFGH",
			ExpiresIn:               600,
			Interval:                1,
		})
	})
	mux.HandleFunc(protocol.PairPollPath, func(w http.ResponseWriter, r *http.Request) {
		var req protocol.PairPollRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode poll request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if req.DeviceCode != "device-secret" {
			t.Errorf("poll device code = %q", req.DeviceCode)
		}
		if polls.Add(1) == 1 {
			writeTestJSON(t, w, protocol.PairPollResponse{Status: protocol.StatusSlowDown, Interval: 1})
			return
		}
		if polls.Load() == 2 {
			writeTestJSON(t, w, protocol.PairPollResponse{Status: protocol.StatusPending})
			return
		}
		writeTestJSON(t, w, protocol.PairPollResponse{
			Status:  protocol.StatusApproved,
			Token:   "agent-token",
			AgentID: "agent-1",
			WSURL:   "wss://connect.myud.ru/agent/ws",
		})
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	baseURL = srv.URL

	client, err := New(srv.URL, srv.Client(), "myud/test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	var waits []time.Duration
	client.sleep = func(ctx context.Context, interval time.Duration) error {
		waits = append(waits, interval)
		return ctx.Err()
	}

	var prompt Prompt
	result, err := client.Link(context.Background(), Options{
		Name:     "home-server",
		Platform: "linux",
		Arch:     "amd64",
		Version:  "0.1.0",
		OnPrompt: func(p Prompt) { prompt = p },
	})
	if err != nil {
		t.Fatalf("Link: %v", err)
	}
	if result.Token != "agent-token" || result.AgentID != "agent-1" || result.WSURL != "wss://connect.myud.ru/agent/ws" {
		t.Fatalf("result = %+v", result)
	}
	if prompt.UserCode != "ABCD-EFGH" {
		t.Fatalf("prompt user code = %q", prompt.UserCode)
	}
	if prompt.VerificationURI != baseURL+"/agent/link" {
		t.Fatalf("prompt verification URI = %q", prompt.VerificationURI)
	}
	if prompt.VerificationURIComplete != baseURL+"/agent/link?code=ABCD-EFGH" {
		t.Fatalf("prompt complete URI = %q", prompt.VerificationURIComplete)
	}
	if prompt.ExpiresIn != 10*time.Minute {
		t.Fatalf("prompt expires in = %s", prompt.ExpiresIn)
	}
	if got := polls.Load(); got != 3 {
		t.Fatalf("poll count = %d, want 3", got)
	}
	if waits[0] != time.Second || waits[1] != 6*time.Second || waits[2] != 6*time.Second {
		t.Fatalf("poll waits = %v, want [1s 6s 6s]", waits)
	}
}

func TestLinkDenied(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc(protocol.PairStartPath, func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(t, w, protocol.PairStartResponse{
			DeviceCode:      "device-secret",
			UserCode:        "ABCD-EFGH",
			VerificationURI: "https://myud.ru/link",
		})
	})
	mux.HandleFunc(protocol.PairPollPath, func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(t, w, protocol.PairPollResponse{Status: protocol.StatusDenied})
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	client, err := New(srv.URL, srv.Client(), "myud/test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	client.sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	_, err = client.Link(context.Background(), Options{Name: "home"})
	if !errors.Is(err, ErrDenied) {
		t.Fatalf("Link error = %v, want ErrDenied", err)
	}
}

func TestLinkExpired(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc(protocol.PairStartPath, func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(t, w, protocol.PairStartResponse{
			DeviceCode:      "device-secret",
			UserCode:        "ABCD-EFGH",
			VerificationURI: "https://myud.ru/link",
		})
	})
	mux.HandleFunc(protocol.PairPollPath, func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(t, w, protocol.PairPollResponse{Status: protocol.StatusExpired})
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	client, err := New(srv.URL, srv.Client(), "myud/test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	client.sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	_, err = client.Link(context.Background(), Options{Name: "home"})
	if !errors.Is(err, ErrExpired) {
		t.Fatalf("Link error = %v, want ErrExpired", err)
	}
}

func TestLinkRejectsInsecureWSURL(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc(protocol.PairStartPath, func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(t, w, protocol.PairStartResponse{
			DeviceCode:      "device-secret",
			UserCode:        "ABCD-EFGH",
			VerificationURI: "https://myud.ru/link",
		})
	})
	mux.HandleFunc(protocol.PairPollPath, func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(t, w, protocol.PairPollResponse{
			Status: protocol.StatusApproved,
			Token:  "agent-token",
			WSURL:  "ws://connect.myud.ru/agent/ws",
		})
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	client, err := New(srv.URL, srv.Client(), "myud/test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	client.sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	if _, err := client.Link(context.Background(), Options{Name: "home"}); err == nil {
		t.Fatal("Link accepted an insecure ws_url")
	}
}

func TestLinkRequiresVerificationURL(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc(protocol.PairStartPath, func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(t, w, protocol.PairStartResponse{
			DeviceCode: "device-secret",
			UserCode:   "ABCD-EFGH",
		})
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	client, err := New(srv.URL, srv.Client(), "myud/test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := client.Link(context.Background(), Options{Name: "home"}); err == nil {
		t.Fatal("Link accepted a response without verification URI")
	}
}

func TestNewRejectsPlainHTTPForPublicHost(t *testing.T) {
	t.Parallel()
	if _, err := New("http://myud.ru", nil, "myud/test"); err == nil {
		t.Fatal("New accepted plain HTTP for a public host")
	}
}

func writeTestJSON(t *testing.T, w http.ResponseWriter, v any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Errorf("encode test response: %v", err)
	}
}
