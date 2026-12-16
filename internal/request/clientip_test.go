package request

import (
	"net/http/httptest"
	"testing"
)

func TestClientIP(t *testing.T) {
	proxies, err := ParsePrefixes("10.0.0.0/8, 127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name       string
		remoteAddr string
		xff        []string
		trusted    bool
		want       string
	}{
		{
			name:       "no proxies configured ignores header",
			remoteAddr: "203.0.113.7:5000",
			xff:        []string{"1.2.3.4"},
			want:       "203.0.113.7",
		},
		{
			name:       "untrusted peer cannot spoof",
			remoteAddr: "203.0.113.7:5000",
			xff:        []string{"1.2.3.4"},
			trusted:    true,
			want:       "203.0.113.7",
		},
		{
			name:       "trusted proxy, single hop",
			remoteAddr: "10.0.0.5:443",
			xff:        []string{"198.51.100.20"},
			trusted:    true,
			want:       "198.51.100.20",
		},
		{
			name:       "forged leftmost entry is ignored",
			remoteAddr: "10.0.0.5:443",
			xff:        []string{"6.6.6.6, 198.51.100.20"},
			trusted:    true,
			want:       "198.51.100.20",
		},
		{
			name:       "skips chained internal proxies",
			remoteAddr: "127.0.0.1:8080",
			xff:        []string{"198.51.100.20, 10.1.2.3"},
			trusted:    true,
			want:       "198.51.100.20",
		},
		{
			name:       "multiple header lines are joined in order",
			remoteAddr: "10.0.0.5:443",
			xff:        []string{"6.6.6.6", "198.51.100.20"},
			trusted:    true,
			want:       "198.51.100.20",
		},
		{
			name:       "trusted proxy without header falls back to peer",
			remoteAddr: "10.0.0.5:443",
			trusted:    true,
			want:       "10.0.0.5",
		},
		{
			name:       "malformed hop stops the walk",
			remoteAddr: "10.0.0.5:443",
			xff:        []string{"198.51.100.20, not-an-ip"},
			trusted:    true,
			want:       "10.0.0.5",
		},
		{
			name:       "ipv6 client",
			remoteAddr: "10.0.0.5:443",
			xff:        []string{"2001:db8::1"},
			trusted:    true,
			want:       "2001:db8::1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = tt.remoteAddr
			for _, v := range tt.xff {
				r.Header.Add("X-Forwarded-For", v)
			}

			trusted := proxies
			if !tt.trusted {
				trusted = nil
			}

			if got := ClientIP(r, trusted); got != tt.want {
				t.Errorf("ClientIP() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParsePrefixesRejectsGarbage(t *testing.T) {
	if _, err := ParsePrefixes("10.0.0.0/8, nope"); err == nil {
		t.Fatal("expected an error for an invalid entry")
	}
}
