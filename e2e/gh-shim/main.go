// Command gh is a test-only stand-in for the GitHub CLI in the end-to-end suite.
// The Controller's issue poller runs `gh api <endpoint> [-f|-F key=value]...
// [--method METHOD]` with GH_TOKEN in its environment; this forwards those calls
// to e2e/fake-github over the Compose network. It is mounted only by e2e/compose.yaml
// and is never part of the production image. It uses the Go standard library alone.
package main

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const fakeGitHub = "http://github-fake:8080"

func fail(message string) {
	fmt.Fprintln(os.Stderr, "gh:", message)
	os.Exit(2)
}

func main() {
	args := os.Args[1:]
	if len(args) < 2 || args[0] != "api" {
		fail("only `gh api <endpoint>` is supported by the e2e shim")
	}
	endpoint := strings.TrimPrefix(args[1], "/")
	method := http.MethodGet
	fields := url.Values{}
	for i := 2; i < len(args); i++ {
		switch args[i] {
		case "-f", "-F":
			if i+1 >= len(args) {
				fail("missing value for " + args[i])
			}
			key, value, ok := strings.Cut(args[i+1], "=")
			if !ok {
				fail("fields must be key=value")
			}
			fields.Set(key, value)
			i++
		case "--method":
			if i+1 >= len(args) {
				fail("missing value for --method")
			}
			method = strings.ToUpper(args[i+1])
			i++
		default:
			fail("unsupported argument " + args[i])
		}
	}
	token := os.Getenv("GH_TOKEN")
	if token == "" {
		fail("GH_TOKEN is required")
	}
	target := fakeGitHub + "/" + endpoint
	if method != http.MethodGet && len(fields) > 0 {
		fail("fields are only supported with GET")
	}
	if len(fields) > 0 {
		target += "?" + fields.Encode()
	}
	request, err := http.NewRequest(method, target, nil)
	if err != nil {
		fail("invalid request")
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/vnd.github+json")
	response, err := (&http.Client{Timeout: 30 * time.Second}).Do(request)
	if err != nil {
		fail("request failed")
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		fail("read response failed")
	}
	if response.StatusCode/100 != 2 {
		// Real gh prints "HTTP <status>" on failure; the poller reads that to classify a 403.
		fmt.Fprintf(os.Stderr, "gh: HTTP %d: %s\n", response.StatusCode, strings.TrimSpace(string(body)))
		os.Exit(1)
	}
	_, _ = os.Stdout.Write(body)
}
