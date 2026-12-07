package groupchat

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"strings"
	"time"
)

func Identity(platform, app, id string) string { return platform + ":" + app + ":" + id }

func FileName(name string) bool {
	return name != "" && len(name) <= 200 && path.Base(name) == name && name != "." && name != ".." && !strings.ContainsAny(name, "\\:\x00\r\n")
}

func AllowedURL(raw string, roots ...string) bool {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 8192 || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Port() != "" && u.Port() != "443" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, root := range roots {
		if host == root || strings.HasSuffix(host, "."+root) {
			return true
		}
	}
	return false
}

// Signed URLs receive no app credentials. DNS is checked and pinned at each
// connection; redirects and system proxies cannot bypass the origin policy.
func HTTPClient() *http.Client {
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 20 * time.Second}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return nil, fmt.Errorf("media DNS failed")
		}
		for _, ip := range ips {
			ip = ip.Unmap()
			if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				return nil, fmt.Errorf("media address is not public")
			}
			for _, block := range []string{"100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001::/32", "2001:db8::/32", "2002::/16", "64:ff9b::/96", "64:ff9b:1::/48", "::/96", "fec0::/10"} {
				if netip.MustParsePrefix(block).Contains(ip) {
					return nil, fmt.Errorf("media address is reserved")
				}
			}
		}
		dialer := net.Dialer{Timeout: 15 * time.Second}
		for _, ip := range ips {
			if c, e := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port)); e == nil {
				return c, nil
			}
		}
		return nil, fmt.Errorf("media connection failed")
	}
	return &http.Client{Transport: transport, Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func ReadBody(resp *http.Response, budget int64) ([]byte, error) {
	defer resp.Body.Close()
	if budget <= 0 || resp.StatusCode != http.StatusOK || resp.ContentLength > budget {
		return nil, fmt.Errorf("attachment invalid or too large")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, budget+1))
	if err != nil || int64(len(data)) > budget {
		return nil, fmt.Errorf("attachment incomplete or too large")
	}
	return data, nil
}
