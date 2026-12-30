package netutil

import "testing"

func TestIsAllowedLAN(t *testing.T) {
	cases := []struct {
		name      string
		addr      string
		lan       bool
		tailscale bool
		want      bool
	}{
		{"loopback ipv4 always allowed", "127.0.0.1:54321", false, false, true},
		{"loopback ipv6 always allowed", "[::1]:54321", false, false, true},
		{"lan 192.168 allowed when lan on", "192.168.1.50:12345", true, false, true},
		{"lan 192.168 blocked when lan off", "192.168.1.50:12345", false, false, false},
		{"lan 10.x allowed", "10.0.0.2:8080", true, false, true},
		{"lan 172.16 allowed", "172.16.5.4:8080", true, false, true},
		{"ipv4-mapped ipv6 lan allowed", "[::ffff:192.168.1.50]:12345", true, false, true},
		{"ipv4-mapped ipv6 public blocked", "[::ffff:8.8.8.8]:12345", true, true, false},
		{"public ip blocked", "8.8.8.8:12345", true, true, false},
		{"tailscale blocked by default", "100.64.1.2:12345", true, false, false},
		{"tailscale allowed when enabled", "100.64.1.2:12345", true, true, true},
		{"tailscale blocked when lan off", "100.64.1.2:12345", false, true, false},
		{"invalid addr blocked", "not-an-ip", true, true, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := IsAllowedLAN(tc.addr, tc.lan, tc.tailscale)
			if got != tc.want {
				t.Fatalf("IsAllowedLAN(%q, lan=%v, ts=%v) = %v, want %v",
					tc.addr, tc.lan, tc.tailscale, got, tc.want)
			}
		})
	}
}
