package webresearch

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/leehosanganson/factory/internal/netguard"
)

// Limits for one page fetch.
const (
	userAgent      = "Factory web research"
	requestTimeout = 10 * time.Second
	maxBodyBytes   = 2 << 20
	maxRedirects   = 3
	maxURLBytes    = 2048
)

// Fetch errors have fixed text, so no page URL or host reaches a log or the browser.
var (
	errPageURL       = errors.New("the page link is not an allowed web address")
	errPageAddress   = errors.New("the page host is not a public address")
	errPageRedirects = errors.New("the page redirected too many times")
	errPageFetch     = errors.New("the page could not be read")
	errPageStatus    = errors.New("the page did not answer with a page")
	errPageType      = errors.New("the page is not HTML or plain text")
	errPageTooLarge  = errors.New("the page is too large")
)

// resolveFunc looks up a host's addresses; dialFunc connects to one address
// given as ip:port. Tests replace both to reach local fake pages as if they
// were public.
type (
	resolveFunc func(ctx context.Context, host string) ([]netip.Addr, error)
	dialFunc    func(ctx context.Context, network, address string) (net.Conn, error)
)

// fetcher reads public web pages. It resolves each host itself at dial time,
// refuses the connection when any address is not public, and then connects to
// the checked address, so a second DNS answer cannot redirect it. Every
// redirect is a new connection and is checked again.
type fetcher struct {
	client  *http.Client
	resolve resolveFunc
	dial    dialFunc
}

func newFetcher(resolve resolveFunc, dial dialFunc, timeout time.Duration) *fetcher {
	if resolve == nil {
		resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	if dial == nil {
		dial = (&net.Dialer{Timeout: timeout, Control: publicDialControl}).DialContext
	}
	f := &fetcher{resolve: resolve, dial: dial}
	transport := &http.Transport{
		Proxy:                  nil,
		DialContext:            f.dialContext,
		DisableKeepAlives:      true,
		DisableCompression:     true,
		ForceAttemptHTTP2:      true,
		TLSHandshakeTimeout:    timeout,
		ResponseHeaderTimeout:  timeout,
		MaxResponseHeaderBytes: 64 << 10,
	}
	f.client = &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return errPageRedirects
			}
			return checkPageURL(req.URL)
		},
	}
	return f
}

// checkPageURL accepts only http or https links on the default ports, with a
// host name rather than an IP address and no user name or password.
func checkPageURL(target *url.URL) error {
	if target == nil || target.Scheme != "http" && target.Scheme != "https" || target.Opaque != "" || target.User != nil || len(target.String()) > maxURLBytes {
		return errPageURL
	}
	host := target.Hostname()
	if host == "" {
		return errPageURL
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return errPageURL
	}
	if port := target.Port(); port != "" && port != "80" && port != "443" {
		return errPageURL
	}
	return nil
}

// dialContext resolves the host, refuses it when any address is not public,
// and connects only to the checked addresses.
func (f *fetcher) dialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "80" && port != "443" {
		return nil, errPageAddress
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return nil, errPageAddress
	}
	addrs, err := f.resolve(ctx, host)
	if err != nil || len(addrs) == 0 {
		return nil, errPageFetch
	}
	for _, addr := range addrs {
		if !netguard.PublicAddress(addr) {
			return nil, errPageAddress
		}
	}
	for _, addr := range addrs {
		conn, err := f.dial(ctx, network, net.JoinHostPort(addr.Unmap().String(), port))
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, errPageFetch
}

// publicDialControl is a last check on the address the socket really connects to.
func publicDialControl(_, address string, _ syscall.RawConn) error {
	addrPort, err := netip.ParseAddrPort(address)
	if err != nil || !netguard.PublicAddress(addrPort.Addr()) {
		return errPageAddress
	}
	if port := addrPort.Port(); port != 80 && port != 443 {
		return errPageAddress
	}
	return nil
}

// fetchedPage is one page read from the web.
type fetchedPage struct {
	URL   string
	Title string
	Text  string
}

// fetch reads one page and returns its text.
func (f *fetcher) fetch(ctx context.Context, rawURL string) (fetchedPage, error) {
	target, err := url.Parse(rawURL)
	if err != nil {
		return fetchedPage{}, errPageURL
	}
	if err := checkPageURL(target); err != nil {
		return fetchedPage{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return fetchedPage{}, errPageURL
	}
	request.Header.Set("User-Agent", userAgent)
	request.Header.Set("Accept", "text/html, application/xhtml+xml, text/plain;q=0.9")
	request.Header.Set("Accept-Encoding", "gzip")
	response, err := f.client.Do(request)
	if err != nil {
		for _, known := range []error{errPageURL, errPageAddress, errPageRedirects} {
			if errors.Is(err, known) {
				return fetchedPage{}, known
			}
		}
		return fetchedPage{}, errPageFetch
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fetchedPage{}, errPageStatus
	}
	mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil {
		return fetchedPage{}, errPageType
	}
	switch mediaType {
	case "text/html", "application/xhtml+xml", "text/plain":
	default:
		return fetchedPage{}, errPageType
	}
	body, err := readLimitedBody(response)
	if err != nil {
		return fetchedPage{}, err
	}
	page := fetchedPage{URL: response.Request.URL.String()}
	if mediaType == "text/plain" {
		page.Text = plainText(string(body))
	} else {
		page.Title, page.Text = htmlText(string(body))
	}
	return page, nil
}

// readLimitedBody reads at most maxBodyBytes, both as sent and after gzip is undone.
func readLimitedBody(response *http.Response) ([]byte, error) {
	if response.ContentLength > maxBodyBytes {
		return nil, errPageTooLarge
	}
	var reader io.ReadCloser = http.MaxBytesReader(nil, response.Body, maxBodyBytes)
	switch strings.ToLower(strings.TrimSpace(response.Header.Get("Content-Encoding"))) {
	case "", "identity":
	case "gzip", "x-gzip":
		unzipped, err := gzip.NewReader(reader)
		if err != nil {
			return nil, bodyError(err)
		}
		defer unzipped.Close()
		reader = http.MaxBytesReader(nil, unzipped, maxBodyBytes)
	default:
		return nil, errPageType
	}
	body, err := io.ReadAll(reader)
	if err != nil {
		return nil, bodyError(err)
	}
	return body, nil
}

func bodyError(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return errPageTooLarge
	}
	return errPageFetch
}
