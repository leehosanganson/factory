package restweb

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var updateRouteAnswers = flag.Bool("update-route-answers", false, "rewrite testdata/route_answers.txt with the answers the dashboard gives now")

// firstWrite is a response that ends its request at the first byte of the body, so a stream answers and stops.
type firstWrite struct {
	*httptest.ResponseRecorder
	stop context.CancelFunc
}

func (w firstWrite) Write(data []byte) (int, error) {
	defer w.stop()
	return w.ResponseRecorder.Write(data)
}

// WriteString hides the recorder's own, which would not stop the request.
func (w firstWrite) WriteString(data string) (int, error) { return w.Write([]byte(data)) }

func (w firstWrite) SetWriteDeadline(time.Time) error { return nil }

// routeAnswerSession signs in and returns a function that sends one request to /ui/api as that person.
func routeAnswerSession(t *testing.T, handler http.Handler, token string) func(method, path string) string {
	t.Helper()
	var cookie *http.Cookie
	var session struct {
		CSRF string `json:"csrf"`
	}
	if token != "" {
		login := httptest.NewRequest(http.MethodPost, "/ui/login", strings.NewReader(url.Values{"token": {token}}.Encode()))
		login.Host = "factory.example"
		login.Header.Set("Origin", "https://factory.example")
		login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, login)
		if response.Code != http.StatusOK || len(response.Result().Cookies()) == 0 || json.Unmarshal(response.Body.Bytes(), &session) != nil {
			t.Fatalf("login status=%d body=%s", response.Code, response.Body.String())
		}
		cookie = response.Result().Cookies()[0]
	}
	return func(method, path string) string {
		ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		request := httptest.NewRequest(method, "/ui/api"+path, strings.NewReader("")).WithContext(ctx)
		request.Host = "factory.example"
		request.Header.Set("Origin", "https://factory.example")
		request.Header.Set("X-CSRF-Token", session.CSRF)
		request.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			request.AddCookie(cookie)
		}
		w := firstWrite{httptest.NewRecorder(), stop}
		handler.ServeHTTP(w, request)
		answer := fmt.Sprint(w.Code)
		if allow, ok := w.Header()["Allow"]; ok {
			answer += fmt.Sprintf(" %q", strings.Join(allow, "|"))
		}
		// Only the API answers in JSON, so a 404 without a code is the dashboard's own refusal.
		var body struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if w.Code >= 400 && json.Unmarshal(w.Body.Bytes(), &body) == nil && body.Error.Code != "" {
			answer += " " + body.Error.Code
		} else if w.Code == http.StatusNotFound {
			answer += " refused"
		}
		return answer
	}
}

// apiPaths are the paths of the API's file of route answers.
func apiPaths(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "api", "testdata", "route_answers.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "/") && !slices.Contains(paths, line) {
			paths = append(paths, line)
		}
	}
	return paths
}

// The file holds the answers the dashboard gives for every path in the API's file of the same name, with
// every {name} in a path set to x. To add a route, add it there first, then run this test with
// -update-route-answers and read the change.
func TestRouteAnswers(t *testing.T) {
	paths := apiPaths(t)
	handler := testWebHandler(t)
	callers := []struct {
		name string
		send func(method, path string) string
	}{
		{"admin", routeAnswerSession(t, handler, "web-test-token")},
		{"submitter", routeAnswerSession(t, handler, "submitter-test-token")},
		{"no sign-in", routeAnswerSession(t, handler, "")},
	}
	var groups []string
	byGroup := map[string][]string{}
	for _, path := range paths {
		target := path
		for _, name := range []string{"thread", "job", "goal", "event", "template", "schedule", "project", "action", "asset"} {
			target = strings.ReplaceAll(target, "{"+name+"}", "x")
		}
		var group strings.Builder
		for _, caller := range callers {
			var answers []string
			methods := map[string][]string{}
			for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions} {
				answer := caller.send(method, target)
				if methods[answer] == nil {
					answers = append(answers, answer)
				}
				methods[answer] = append(methods[answer], method)
			}
			for i, answer := range answers {
				answers[i] = strings.Join(methods[answer], " ") + " " + answer
			}
			fmt.Fprintf(&group, "  %s: %s\n", caller.name, strings.Join(answers, "; "))
		}
		if byGroup[group.String()] == nil {
			groups = append(groups, group.String())
		}
		byGroup[group.String()] = append(byGroup[group.String()], path)
	}
	var got strings.Builder
	for i, group := range groups {
		if i > 0 {
			got.WriteString("\n")
		}
		fmt.Fprintf(&got, "%s%s\n", group, strings.Join(byGroup[group], "\n"))
	}
	file := filepath.Join("testdata", "route_answers.txt")
	if *updateRouteAnswers {
		if err := os.WriteFile(file, []byte(got.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Split(string(data), "\n")
	for i, line := range strings.Split(got.String(), "\n") {
		if i >= len(want) || line != want[i] {
			t.Fatalf("answers changed at line %d of %s: got %q. Run with -update-route-answers and read the diff.", i+1, file, line)
		}
	}
}
