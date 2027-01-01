package restprovider

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestCheckLog(t *testing.T) {
	stamp := "2027-01-01T10:00:00.1234567Z "
	for _, tc := range []struct {
		name, log, location, want string
		status                    int
		permission, fails         bool
	}{
		{name: "ends at the error", log: "\ufeff" + stamp + "##[group]Run npm test\r\n" + stamp + "expected 3, got 2\n" + stamp + "##[endgroup]\n" + stamp + "##[error]Process completed with exit code 1.\n" + stamp + "Cleaning up orphan processes\n", want: "expected 3, got 2\nError: Process completed with exit code 1."},
		{name: "no error mark", log: stamp + "killed\n", want: "killed\n"},
		{name: "long", log: strings.Repeat("0123456789\n", 20000) + "the end", want: "the end"},
		{name: "one endless line", log: strings.Repeat("x", 200000), want: ""},
		{name: "permission", status: 403, permission: true, fails: true},
		{name: "expired", status: 410, fails: true},
		{name: "plain address elsewhere", location: "http://logs.example/file", fails: true},
		{name: "address with a name in it", location: "https://user:word@logs.example/file", fails: true},
		{name: "no address", location: "-", fails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/example/shop/actions/jobs/7/logs":
					if r.Header.Get("Authorization") != "Bearer fake" {
						t.Error("GitHub got no token")
					}
					if tc.status != 0 {
						w.WriteHeader(tc.status)
						fmt.Fprint(w, `{"message":"Resource not accessible by personal access token"}`)
						return
					}
					switch tc.location {
					case "":
						w.Header().Set("Location", "http://"+r.Host+"/signed?sig=1")
					case "-":
					default:
						w.Header().Set("Location", tc.location)
					}
					w.WriteHeader(302)
				case "/signed":
					if r.Header.Get("Authorization") != "" {
						t.Error("the file store got the GitHub token")
					}
					fmt.Fprint(w, tc.log)
				default:
					t.Errorf("unexpected request %s", r.URL)
				}
			}))
			defer srv.Close()
			pub := NewGitHubPublisherWithTokenPushAt(srv.URL, "fake", srv.Client(), nil)
			got, err := pub.CheckLog(t.Context(), "example/shop", restjobs.GitHubFailure{LogID: 7})
			var permission MissingCheckPermission
			if (err != nil) != tc.fails || errors.As(err, &permission) != tc.permission || tc.permission && permission != "Actions" {
				t.Fatal(got, err)
			}
			if !strings.HasSuffix(got, tc.want) || tc.name != "long" && got != tc.want || len(got) > checkLogTail {
				t.Fatalf("%.300q", got)
			}
			if _, err := pub.CheckLog(t.Context(), "example/shop", restjobs.GitHubFailure{}); err == nil {
				t.Fatal("a check of another app has no log here")
			}
		})
	}
}
