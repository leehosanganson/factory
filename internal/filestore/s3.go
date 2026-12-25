package filestore

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type S3Config struct {
	Endpoint, Region, Bucket, Prefix     string
	AccessKeyID, SecretAccessKey, CAFile string
	AllowHTTP                            bool
}

type s3 struct {
	config S3Config
	client *http.Client
}

var safePart = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

func (c S3Config) Validate() error {
	u, err := url.Parse(c.Endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" && u.Path != "/" || strings.ContainsAny(c.Endpoint, "?#") || u.Scheme != "https" && u.Scheme != "http" {
		return errors.New("invalid file_store.endpoint")
	}
	if strings.HasSuffix(u.Host, ":") {
		return errors.New("invalid file_store.endpoint port")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return errors.New("invalid file_store.endpoint port")
		}
	}
	if u.Scheme == "http" && !c.AllowHTTP && u.Hostname() != "localhost" && !net.ParseIP(u.Hostname()).IsLoopback() {
		return errors.New("file_store.endpoint requires HTTPS unless file_store.allow_http is true")
	}
	if !safePart.MatchString(c.Region) {
		return errors.New("invalid file_store.region")
	}
	if !safePart.MatchString(c.Bucket) {
		return errors.New("invalid file_store.bucket")
	}
	if p := strings.TrimSuffix(c.Prefix, "/"); c.Prefix != "" && (p == "" || path.Clean(p) != p || strings.HasPrefix(p, "/") || p == "." || p == ".." || strings.HasPrefix(p, "../") || strings.ContainsAny(p, "\\\r\n\x00")) {
		return errors.New("invalid file_store.prefix")
	}
	return nil
}

func NewS3(c S3Config) (Store, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if !safePart.MatchString(c.AccessKeyID) {
		return nil, errors.New("invalid file_store.access_key_id_file")
	}
	if c.SecretAccessKey == "" || strings.ContainsAny(c.SecretAccessKey, "\r\n") {
		return nil, errors.New("invalid file_store.secret_access_key_file")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DisableCompression = true
	if c.CAFile != "" {
		cert, err := os.ReadFile(c.CAFile)
		pool := x509.NewCertPool()
		if err != nil || !pool.AppendCertsFromPEM(cert) {
			return nil, errors.New("invalid file_store.ca_file")
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	return &s3{c, &http.Client{Timeout: 15 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func mac(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func (c S3Config) sign(r *http.Request, sum string, now time.Time) {
	stamp := now.UTC().Format("20060102T150405Z")
	day := stamp[:8]
	r.Header.Set("X-Amz-Date", stamp)
	r.Header.Set("X-Amz-Content-Sha256", sum)
	headers := "host:" + r.Host + "\n"
	names := "host"
	if v := r.Header.Get("Range"); v != "" {
		headers += "range:" + v + "\n"
		names += ";range"
	}
	headers += "x-amz-content-sha256:" + sum + "\nx-amz-date:" + stamp + "\n"
	names += ";x-amz-content-sha256;x-amz-date"
	canonical := strings.Join([]string{r.Method, r.URL.EscapedPath(), "", headers, names, sum}, "\n")
	scope := day + "/" + c.Region + "/s3/aws4_request"
	data := fmt.Sprintf("AWS4-HMAC-SHA256\n%s\n%s\n%x", stamp, scope, sha256.Sum256([]byte(canonical)))
	key := []byte("AWS4" + c.SecretAccessKey)
	for _, part := range strings.Split(scope, "/") {
		key = mac(key, part)
	}
	r.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s,SignedHeaders=%s,Signature=%x", c.AccessKeyID, scope, names, mac(key, data)))
}

var errS3 = errors.New("S3 request failed")

type s3Body struct{ io.ReadCloser }

func (b s3Body) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && err != io.EOF {
		return n, errS3
	}
	return n, err
}
func (b s3Body) Close() error {
	if b.ReadCloser.Close() != nil {
		return errS3
	}
	return nil
}

func (s *s3) request(ctx context.Context, method, key string, payload []byte, sum string) (io.ReadCloser, error) {
	c := s.config
	target := strings.TrimSuffix(c.Endpoint, "/") + "/" + c.Bucket
	if method != "HEAD" {
		if !validKey.MatchString(key) {
			return nil, errKey
		}
		object := path.Join(c.Prefix, key)
		target += "/" + strings.ReplaceAll(strings.ReplaceAll(url.QueryEscape(object), "+", "%20"), "%2F", "/")
	}
	r, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(payload))
	if err != nil {
		return nil, errS3
	}
	if sum == "" {
		sum = fmt.Sprintf("%x", sha256.Sum256(nil))
	}
	c.sign(r, sum, time.Now())
	resp, err := s.client.Do(r)
	if err != nil {
		return nil, errS3
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if method == "GET" {
			return s3Body{resp.Body}, nil
		}
		resp.Body.Close()
		return nil, nil
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	// S3 answers a delete of a missing object with 204, so a 404 there is a wrong bucket or address.
	if resp.StatusCode == 404 && method == "GET" {
		return nil, ErrNotFound
	}
	return nil, fmt.Errorf("S3 returned HTTP %d", resp.StatusCode)
}
func (s *s3) Check(ctx context.Context) error {
	_, err := s.request(ctx, "HEAD", "", nil, "")
	return err
}
func (s *s3) Put(ctx context.Context, key string, r io.Reader, size int64, sum string) error {
	if !validKey.MatchString(key) {
		return errKey
	}
	var body bytes.Buffer
	if err := copyChecked(ctx, &body, r, size, sum); err != nil {
		return err
	}
	_, err := s.request(ctx, "PUT", key, body.Bytes(), sum)
	return err
}
func (s *s3) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	return s.request(ctx, "GET", key, nil, "")
}
func (s *s3) Delete(ctx context.Context, key string) error {
	_, err := s.request(ctx, "DELETE", key, nil, "")
	return err
}
