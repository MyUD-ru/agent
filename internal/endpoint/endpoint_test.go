package endpoint

import "testing"

func TestValidateBaseURL(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "public origin", in: "https://myud.ru", want: "https://myud.ru"},
		{name: "trailing slash", in: "https://myud.ru/", want: "https://myud.ru"},
		{name: "path prefix", in: "https://myud.ru/base/", want: "https://myud.ru/base"},
		{name: "loopback http", in: "http://localhost:8000", want: "http://localhost:8000"},
		{name: "loopback ipv4 http", in: "http://127.0.0.1:8000/api/", want: "http://127.0.0.1:8000/api"},
		{name: "loopback ipv6 http", in: "http://[::1]:8000", want: "http://[::1]:8000"},
		{name: "remote http", in: "http://myud.ru", wantErr: true},
		{name: "lookalike loopback", in: "http://localhost.evil.example", wantErr: true},
		{name: "wrong scheme", in: "ftp://myud.ru", wantErr: true},
		{name: "user info", in: "https://user:pass@myud.ru", wantErr: true},
		{name: "query", in: "https://myud.ru?a=1", wantErr: true},
		{name: "fragment", in: "https://myud.ru#x", wantErr: true},
		{name: "empty", in: "", wantErr: true},
		{name: "no scheme", in: "myud.ru", wantErr: true},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := ValidateBaseURL(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ValidateBaseURL(%q) = %q, want error", tt.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ValidateBaseURL(%q): %v", tt.in, err)
			}
			if got != tt.want {
				t.Fatalf("ValidateBaseURL(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestValidateWSURL(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		in      string
		wantErr bool
	}{
		{name: "wss", in: "wss://connect.myud.ru/agent/ws"},
		{name: "loopback ws", in: "ws://localhost:8000/agent/ws"},
		{name: "loopback ipv4 ws", in: "ws://127.0.0.1:8000/agent/ws"},
		{name: "loopback ipv6 ws", in: "ws://[::1]:8000/agent/ws"},
		{name: "remote ws", in: "ws://connect.myud.ru/agent/ws", wantErr: true},
		{name: "http scheme", in: "http://connect.myud.ru/agent/ws", wantErr: true},
		{name: "user info", in: "wss://user:pass@connect.myud.ru/agent/ws", wantErr: true},
		{name: "query", in: "wss://connect.myud.ru/agent/ws?token=x", wantErr: true},
		{name: "fragment", in: "wss://connect.myud.ru/agent/ws#x", wantErr: true},
		{name: "empty", in: "", wantErr: true},
		{name: "no scheme", in: "connect.myud.ru/agent/ws", wantErr: true},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateWSURL(tt.in)
			if tt.wantErr && err == nil {
				t.Fatalf("ValidateWSURL(%q) = nil, want error", tt.in)
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("ValidateWSURL(%q): %v", tt.in, err)
			}
		})
	}
}

func TestValidateBrowserURL(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		in      string
		wantErr bool
	}{
		{name: "https with query", in: "https://myud.ru/cabinet/agents/link?code=ABCD"},
		{name: "loopback http", in: "http://localhost:8000/link?code=ABCD"},
		{name: "remote http", in: "http://myud.ru/cabinet/agents/link", wantErr: true},
		{name: "user info", in: "https://user:pass@myud.ru/link", wantErr: true},
		{name: "missing host", in: "https:///link", wantErr: true},
		{name: "empty", in: "", wantErr: true},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateBrowserURL(tt.in)
			if tt.wantErr && err == nil {
				t.Fatalf("ValidateBrowserURL(%q) = nil, want error", tt.in)
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("ValidateBrowserURL(%q): %v", tt.in, err)
			}
		})
	}
}
