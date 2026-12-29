package vault

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/netip"
)

const maxAPIHeaderBytes = 16 << 10

func newAPITransport(host string) *http.Transport {
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	dialer := &net.Dialer{Timeout: apiTimeout}
	return &http.Transport{
		DialContext:            pinnedAPIDialer(host, net.DefaultResolver.LookupNetIP, dialer.DialContext),
		TLSClientConfig:        &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:    apiTimeout,
		ResponseHeaderTimeout:  apiTimeout,
		Protocols:              &protocols,
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: maxAPIHeaderBytes,
	}
}

type apiLookupFunc func(context.Context, string, string) ([]netip.Addr, error)
type apiDialFunc func(context.Context, string, string) (net.Conn, error)

func pinnedAPIDialer(host string, lookup apiLookupFunc, dial apiDialFunc) apiDialFunc {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" || address != net.JoinHostPort(host, "443") {
			return nil, ErrUnavailable
		}
		ctx, cancel := context.WithTimeout(ctx, apiTimeout)
		defer cancel()
		// The final dot prevents resolver search suffixes from changing the name.
		addresses, err := lookup(ctx, "ip", host+".")
		if err != nil || len(addresses) == 0 {
			return nil, ErrUnavailable
		}
		for _, ip := range addresses {
			if !publicAPIAddress(ip) {
				return nil, ErrUnavailable
			}
		}
		// Use a numeric address to prevent a second DNS lookup at connect time.
		conn, err := dial(ctx, "tcp", net.JoinHostPort(addresses[0].String(), "443"))
		if err != nil {
			return nil, ErrUnavailable
		}
		return conn, nil
	}
}

// Only public global unicast addresses are eligible. These exclusions cover
// special-use ranges that the generic unicast classification can admit.
var nonPublicAPIRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("168.63.129.16/32"), // Azure platform service address.
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.31.196.0/24"),
	netip.MustParsePrefix("192.52.193.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("192.175.48.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2620:4f:8000::/48"),
	netip.MustParsePrefix("3fff::/20"),
}

var publicIPv6Unicast = netip.MustParsePrefix("2000::/3")

func publicAPIAddress(ip netip.Addr) bool {
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is4In6() || ip.Zone() != "" {
		return false
	}
	if ip.Is6() {
		if !publicIPv6Unicast.Contains(ip) {
			return false
		}
		// ISATAP embeds an IPv4 address in an otherwise global IPv6 prefix.
		address := ip.As16()
		if (address[8] == 0 || address[8] == 2) && address[9] == 0 && address[10] == 0x5e && address[11] == 0xfe {
			return false
		}
	}
	for _, excluded := range nonPublicAPIRanges {
		if excluded.Contains(ip) {
			return false
		}
	}
	return true
}
