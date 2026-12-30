package netutil

import (
	"net"
	"net/netip"
	"sort"
	"strings"
)

var (
	privatePrefixes = []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("169.254.0.0/16"),
		netip.MustParsePrefix("fe80::/10"),
		netip.MustParsePrefix("fc00::/7"),
	}
	tailscalePrefix  = netip.MustParsePrefix("100.64.0.0/10")
	linkLocal4Prefix = netip.MustParsePrefix("169.254.0.0/16")
	benchmarkPrefix  = netip.MustParsePrefix("198.18.0.0/15")
	rfc1918_192      = netip.MustParsePrefix("192.168.0.0/16")
	rfc1918_10       = netip.MustParsePrefix("10.0.0.0/8")
	rfc1918_172      = netip.MustParsePrefix("172.16.0.0/12")
)

// LANInterface describes a detected local network interface IP suitable for phone access.
type LANInterface struct {
	Name     string `json:"name"`
	IP       string `json:"ip"`
	Kind     string `json:"kind"`
	Priority int    `json:"priority"`
}

func parseRemoteAddr(remoteAddr string) (netip.Addr, bool) {
	host := strings.TrimSpace(remoteAddr)
	if host == "" {
		return netip.Addr{}, false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	// Strip IPv6 brackets if passed without a port.
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	// Strip IPv6 zone identifier (e.g. fe80::1%eth0).
	if idx := strings.IndexByte(host, '%'); idx >= 0 {
		host = host[:idx]
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

// IsLoopback reports whether remoteAddr is a loopback address.
func IsLoopback(remoteAddr string) bool {
	addr, ok := parseRemoteAddr(remoteAddr)
	if !ok {
		return false
	}
	return addr.IsLoopback()
}

// IsAllowedLAN checks whether remoteAddr is allowed under the current LAN / Tailscale settings.
func IsAllowedLAN(remoteAddr string, lanEnabled bool, allowTailscale bool) bool {
	addr, ok := parseRemoteAddr(remoteAddr)
	if !ok {
		return false
	}
	if addr.IsLoopback() {
		return true
	}
	if !lanEnabled {
		return false
	}
	for _, p := range privatePrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	if allowTailscale && tailscalePrefix.Contains(addr) {
		return true
	}
	return false
}

// DetectLANIPs enumerates active private IPv4 interfaces sorted by likelihood of being the primary LAN IP.
func DetectLANIPs() []LANInterface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return []LANInterface{}
	}

	var result []LANInterface
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		isVirtual := isVirtualAdapter(iface.Name)
		for _, raw := range addrs {
			ipNet, ok := raw.(*net.IPNet)
			if !ok {
				continue
			}
			addr, ok := netip.AddrFromSlice(ipNet.IP)
			if !ok {
				continue
			}
			addr = addr.Unmap()
			if !addr.Is4() || addr.IsLoopback() {
				continue
			}
			if linkLocal4Prefix.Contains(addr) || benchmarkPrefix.Contains(addr) {
				continue
			}

			kind := ""
			priority := 100
			switch {
			case rfc1918_192.Contains(addr):
				kind = "LAN"
				priority = 10
			case rfc1918_10.Contains(addr):
				kind = "LAN"
				priority = 20
			case rfc1918_172.Contains(addr):
				kind = "LAN"
				priority = 30
			case tailscalePrefix.Contains(addr):
				kind = "Tailscale"
				priority = 50
			default:
				continue
			}

			lowerName := strings.ToLower(iface.Name)
			if strings.Contains(lowerName, "wi-fi") || strings.Contains(lowerName, "wifi") ||
				strings.Contains(lowerName, "wlan") || strings.Contains(lowerName, "无线") ||
				strings.Contains(lowerName, "ethernet") || strings.Contains(lowerName, "以太网") {
				priority -= 3
			}
			if isVirtual && kind != "Tailscale" {
				kind = "Virtual"
				priority += 100
			}

			result = append(result, LANInterface{
				Name:     iface.Name,
				IP:       addr.String(),
				Kind:     kind,
				Priority: priority,
			})
		}
	}

	sort.Slice(result, func(i, j int) bool {
		if result[i].Priority != result[j].Priority {
			return result[i].Priority < result[j].Priority
		}
		return result[i].IP < result[j].IP
	})

	if result == nil {
		return []LANInterface{}
	}
	return result
}

// PickBestLANIP returns the preferred IP if still valid, otherwise the top detected LAN IP.
func PickBestLANIP(ifaces []LANInterface, preferred string) string {
	preferred = strings.TrimSpace(preferred)
	if preferred != "" {
		for _, item := range ifaces {
			if item.IP == preferred {
				return preferred
			}
		}
	}
	if len(ifaces) > 0 {
		return ifaces[0].IP
	}
	return "127.0.0.1"
}

func isVirtualAdapter(name string) bool {
	lower := strings.ToLower(name)
	keywords := []string{
		"vethernet",
		"wsl",
		"vmware",
		"virtualbox",
		"vbox",
		"hyper-v",
		"bluetooth",
		"clash",
		"meta",
		"mihomo",
		"docker",
		"tun",
		"tap",
		"npcap",
		"zerotier",
		"loopback",
	}
	for _, kw := range keywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}
