package netaccess_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/netaccess"
)

func TestParseCIDRList(t *testing.T) {
	tests := []struct {
		name    string
		csv     string
		want    int
		wantErr bool
	}{
		{"empty is nothing", "", 0, false},
		{"blank is nothing", "   ", 0, false},
		{"one entry", "10.0.0.0/8", 1, false},
		{"two entries, spaced", "10.0.0.0/8, 192.168.1.0/24", 2, false},
		{"a trailing comma is ignored", "10.0.0.0/8,", 1, false},
		{"an address with no mask is not a CIDR", "10.0.0.1", 0, true},
		{"nonsense", "not-a-cidr", 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := netaccess.ParseCIDRList(tt.csv)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseCIDRList(%q) succeeded, want an error", tt.csv)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseCIDRList(%q): %v", tt.csv, err)
			}
			if len(got) != tt.want {
				t.Errorf("ParseCIDRList(%q) = %d entries, want %d", tt.csv, len(got), tt.want)
			}
		})
	}
}

// TestClientIP is the table CLAUDE.md asks for: addresses and headers, with
// and without a trusted-proxies list.
func TestClientIP(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		xff        string
		trusted    string
		want       string
	}{
		{
			name:       "no trusted proxies: the header is ignored",
			remoteAddr: "203.0.113.9:1234",
			xff:        "198.51.100.1",
			trusted:    "",
			want:       "203.0.113.9",
		},
		{
			name:       "the peer is not in the trusted list: the header is still ignored",
			remoteAddr: "203.0.113.9:1234",
			xff:        "198.51.100.1",
			trusted:    "10.0.0.0/8",
			want:       "203.0.113.9",
		},
		{
			name:       "a trusted proxy: the header's address is used",
			remoteAddr: "127.0.0.1:5678",
			xff:        "198.51.100.1",
			trusted:    "127.0.0.1/32",
			want:       "198.51.100.1",
		},
		{
			name:       "a trusted proxy chain: the rightmost non-trusted hop wins",
			remoteAddr: "127.0.0.1:5678",
			xff:        "198.51.100.1, 10.0.0.5",
			trusted:    "127.0.0.1/32,10.0.0.0/8",
			want:       "198.51.100.1",
		},
		{
			name:       "a trusted proxy with no header: the peer answers",
			remoteAddr: "127.0.0.1:5678",
			xff:        "",
			trusted:    "127.0.0.1/32",
			want:       "127.0.0.1",
		},
		{
			name:       "every hop in the header is itself trusted: the peer answers",
			remoteAddr: "127.0.0.1:5678",
			xff:        "10.0.0.5, 10.0.0.6",
			trusted:    "127.0.0.1/32,10.0.0.0/8",
			want:       "127.0.0.1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			trusted, err := netaccess.ParseCIDRList(tt.trusted)
			if err != nil {
				t.Fatalf("ParseCIDRList(%q): %v", tt.trusted, err)
			}
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tt.remoteAddr
			if tt.xff != "" {
				r.Header.Set("X-Forwarded-For", tt.xff)
			}
			got := netaccess.ClientIP(r, trusted)
			if got == nil {
				t.Fatalf("ClientIP = nil, want %s", tt.want)
			}
			if got.String() != tt.want {
				t.Errorf("ClientIP = %s, want %s", got.String(), tt.want)
			}
		})
	}
}

func TestMiddleware(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })

	t.Run("an empty allow list admits everyone", func(t *testing.T) {
		h := netaccess.Middleware(nil, nil, netaccess.WriteJSONForbidden, ok)
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "203.0.113.9:1234"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusOK {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
		}
	})

	allow, err := netaccess.ParseCIDRList("10.0.0.0/8")
	if err != nil {
		t.Fatalf("ParseCIDRList: %v", err)
	}

	t.Run("an address on the list is admitted", func(t *testing.T) {
		h := netaccess.Middleware(allow, nil, netaccess.WriteJSONForbidden, ok)
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "10.1.2.3:1234"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusOK {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusOK)
		}
	})

	t.Run("an address off the list is refused with JSON", func(t *testing.T) {
		h := netaccess.Middleware(allow, nil, netaccess.WriteJSONForbidden, ok)
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "203.0.113.9:1234"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusForbidden {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusForbidden)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", ct)
		}
	})

	t.Run("an address off the list is refused with a plain page", func(t *testing.T) {
		h := netaccess.Middleware(allow, nil, netaccess.WritePlainForbidden, ok)
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "203.0.113.9:1234"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusForbidden {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusForbidden)
		}
		if ct := rec.Header().Get("Content-Type"); ct == "application/json" {
			t.Error("Content-Type is application/json, want the plain-text default")
		}
	})

	t.Run("a trusted proxy's forwarded address decides the allowlist too", func(t *testing.T) {
		trusted, err := netaccess.ParseCIDRList("127.0.0.1/32")
		if err != nil {
			t.Fatalf("ParseCIDRList: %v", err)
		}
		h := netaccess.Middleware(allow, trusted, netaccess.WriteJSONForbidden, ok)
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = "127.0.0.1:5678"
		r.Header.Set("X-Forwarded-For", "10.5.5.5")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusOK {
			t.Errorf("status = %d, want %d (the forwarded address is on the allow list)", rec.Code, http.StatusOK)
		}
	})
}
