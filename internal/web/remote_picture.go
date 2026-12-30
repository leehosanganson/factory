package restweb

import (
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const pictureLimit = 10 << 20

var pictureReads = make(chan struct{}, 4)
var errPicture = errors.New("picture unavailable")

func allowedPicture(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.RawPath != "" || strings.Contains(u.Path, "\\") || strings.Contains(u.Path, "/../") {
		return false
	}
	switch u.Host {
	case "github.com":
		return strings.HasPrefix(u.Path, "/user-attachments/assets/")
	case "user-images.githubusercontent.com", "raw.githubusercontent.com", "private-user-images.githubusercontent.com", "github-production-user-asset-6210df.s3.amazonaws.com":
		return true
	}
	return false
}

// IsGlobalUnicast includes private, shared, test and transition ranges. Accept
// native public addresses only, including when DNS returns IPv4 mapped into IPv6.
var reservedPictures = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}

func publicPictureIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" || ip.Is6() && ip.As16()[0]>>5 != 1 {
		return false
	}
	for _, prefix := range reservedPictures {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func dialPicture(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" {
		return nil, errPicture
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return nil, errPicture
	}
	for _, ip := range ips {
		if !publicPictureIP(ip) {
			return nil, errPicture
		}
	}
	// Pin the validated address. The transport still verifies TLS for the original host.
	return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
}

var pictureTransport = &http.Transport{DialContext: dialPicture, DisableCompression: true, MaxResponseHeaderBytes: 32 << 10}

func fetchPicture(ctx context.Context, address string, transport http.RoundTripper) ([]byte, string, error) {
	if len(address) > 4096 {
		return nil, "", errPicture
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	// Only GitHub redirects may supply signed query parameters, never the caller.
	if err != nil || !allowedPicture(req.URL) || req.URL.RawQuery != "" {
		return nil, "", errPicture
	}
	client := http.Client{Transport: transport, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if len(via) > 3 || !allowedPicture(next.URL) {
			return errPicture
		}
		next.Header.Del("Referer")
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", errPicture
	}
	defer resp.Body.Close()
	kind, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || resp.StatusCode != http.StatusOK || resp.ContentLength > pictureLimit {
		return nil, "", errPicture
	}
	switch kind {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
	default:
		return nil, "", errPicture
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, pictureLimit+1))
	if err != nil || len(data) > pictureLimit || http.DetectContentType(data) != kind {
		return nil, "", errPicture
	}
	return data, kind, nil
}

func serveRemotePicture(w http.ResponseWriter, r *http.Request, address string) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	select {
	case pictureReads <- struct{}{}:
		defer func() { <-pictureReads }()
	case <-ctx.Done():
		http.NotFound(w, r)
		return
	}
	data, kind, err := fetchPicture(ctx, address, pictureTransport)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	_, _ = w.Write(data)
}
