package filestore

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func contract(t *testing.T, s Store) {
	ctx := t.Context()
	key := NewKey()
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("zip")))
	if err := s.Check(ctx); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", strings.Repeat("A", 32), key + "a", "../" + key} {
		if s.Put(ctx, bad, strings.NewReader("zip"), 3, sum) == nil || s.Delete(ctx, bad) == nil {
			t.Fatal("accepted invalid key")
		}
		if _, err := s.Get(ctx, bad); err == nil || errors.Is(err, ErrNotFound) {
			t.Fatal("invalid get")
		}
	}
	for _, body := range []string{"bad", "zi", "zipp"} {
		if s.Put(ctx, key, strings.NewReader(body), 3, sum) == nil {
			t.Fatal("accepted wrong content")
		}
	}
	if _, err := s.Get(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Fatal("expected missing file", err)
	}
	if err := s.Put(ctx, key, strings.NewReader("zip"), 3, sum); err != nil {
		t.Fatal(err)
	}
	b, err := s.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(b)
	if b.Close() != nil || err != nil || string(data) != "zip" {
		t.Fatal("bad download")
	}
	for range 2 {
		if err := s.Delete(ctx, key); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Get(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Fatal("not removed")
	}
}
func TestFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "files")
	s := NewFolder(dir)
	contract(t, s)
	old, uploading, other := tempPrefix+NewKey(), tempPrefix+NewKey(), tempPrefix+"mine"
	for _, name := range []string{old, uploading, other} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	yesterday := time.Now().Add(-24 * time.Hour)
	for _, name := range []string{old, other} {
		if err := os.Chtimes(filepath.Join(dir, name), yesterday, yesterday); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, old)); !os.IsNotExist(err) {
		t.Fatal("an old partial upload stayed")
	}
	for _, name := range []string{uploading, other} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal("removed a file that is not a leftover", err)
		}
	}
}
func TestGarage(t *testing.T) {
	env := func(k string) string { return os.Getenv("FACTORY_TEST_S3_" + k) }
	if env("ENDPOINT") == "" {
		t.Skip("no test endpoint")
	}
	s, err := NewS3(S3Config{Endpoint: env("ENDPOINT"), Region: env("REGION"), Bucket: env("BUCKET"), Prefix: env("PREFIX"), AccessKeyID: env("ACCESS_KEY_ID"), SecretAccessKey: env("SECRET_ACCESS_KEY"), AllowHTTP: env("ALLOW_HTTP") == "true", CAFile: env("CA_FILE")})
	if err != nil {
		t.Fatal(err)
	}
	contract(t, s)
}
func TestAWSGetObjectExample(t *testing.T) {
	// Amazon S3 API Reference, Signature Calculations for the Authorization Header, GET Object.
	c := S3Config{AccessKeyID: "AKIAIOSFODNN7EXAMPLE", SecretAccessKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", Region: "us-east-1"}
	r, _ := http.NewRequest("GET", "https://examplebucket.s3.amazonaws.com/test.txt", nil)
	r.Header.Set("Range", "bytes=0-9")
	c.sign(r, fmt.Sprintf("%x", sha256.Sum256(nil)), time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC))
	if !strings.HasSuffix(r.Header.Get("Authorization"), "Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41") {
		t.Fatal("wrong AWS example signature")
	}
}
func fake(t *testing.T, h http.HandlerFunc) *s3 {
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	s, err := NewS3(S3Config{Endpoint: server.URL, Region: "garage", Bucket: "test", Prefix: "a b/+", AccessKeyID: "test-id", SecretAccessKey: "test-secret"})
	if err != nil {
		t.Fatal(err)
	}
	return s.(*s3)
}
func TestS3(t *testing.T) {
	var files sync.Map
	s := fake(t, func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil || r.ContentLength != int64(len(data)) || r.Method != "HEAD" && !strings.HasPrefix(r.RequestURI, "/test/a%20b/%2B/") {
			t.Error("wrong request")
		}
		date := r.Header.Get("X-Amz-Date")
		if len(date) != 16 {
			t.Error("no date")
			return
		}
		scope := date[:8] + "/garage/s3/aws4_request"
		sum := fmt.Sprintf("%x", sha256.Sum256(data))
		names := "host;x-amz-content-sha256;x-amz-date"
		canonical := fmt.Sprintf("%s\n%s\n\nhost:%s\nx-amz-content-sha256:%s\nx-amz-date:%s\n\n%s\n%s", r.Method, r.RequestURI, r.Host, sum, date, names, sum)
		msg := fmt.Sprintf("AWS4-HMAC-SHA256\n%s\n%s\n%x", date, scope, sha256.Sum256([]byte(canonical)))
		key := []byte("AWS4test-secret")
		for _, v := range []string{date[:8], "garage", "s3", "aws4_request", msg} {
			h := hmac.New(sha256.New, key)
			io.WriteString(h, v)
			key = h.Sum(nil)
		}
		want := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=test-id/%s,SignedHeaders=%s,Signature=%x", scope, names, key)
		if r.Header.Get("Authorization") != want || r.Header.Get("X-Amz-Content-Sha256") != sum {
			t.Error("invalid signature")
			w.WriteHeader(403)
			return
		}
		switch r.Method {
		case "HEAD":
			if r.URL.Path != "/test" {
				t.Error("wrong bucket")
			}
		case "GET":
			if b, ok := files.Load(r.URL.Path); ok {
				w.Write(b.([]byte))
			} else {
				w.WriteHeader(404)
			}
		case "PUT":
			files.Store(r.URL.Path, data)
		case "DELETE":
			files.Delete(r.URL.Path)
			w.WriteHeader(204)
		}
	})
	contract(t, s)
}
func TestS3Failure(t *testing.T) {
	for _, code := range []int{403, 404, 500, 302, 0} {
		s := fake(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/trap" {
				t.Error("followed redirect")
				return
			}
			if code == 0 {
				<-r.Context().Done()
				return
			}
			w.Header().Set("Location", "/trap")
			http.Error(w, "private response", code)
		})
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		key := NewKey()
		_, err := s.Get(ctx, key)
		if err == nil || errors.Is(err, ErrNotFound) != (code == 404) {
			t.Fatalf("unexpected result for %d", code)
		}
		if s.Delete(ctx, key) == nil || s.Put(ctx, key, strings.NewReader(""), 0, fmt.Sprintf("%x", sha256.Sum256(nil))) == nil {
			t.Fatalf("a refused change passed for %d", code)
		}
		cancel()
		for _, secret := range []string{key, "test-id", "test-secret", "Signature", "private response"} {
			if strings.Contains(err.Error(), secret) {
				t.Fatal("leak")
			}
		}
	}
}
