// Command fake-github stands in for GitHub in the end-to-end suite. It serves
// the REST calls Factory makes, git smart HTTP for one seeded repository, and
// an inspection endpoint the browser spec reads. It is test-only and uses the
// Go standard library alone. Only the e2efake build sends Factory here.
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/cgi"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

const (
	owner    = "e2e-owner"
	repoName = "sample-app"
	login    = "e2e-fake-user"
	gitPath  = "/" + owner + "/" + repoName + ".git"
)

var (
	token    = os.Getenv("FAKE_GITHUB_TOKEN")
	dataRoot = envOr("FAKE_GITHUB_DATA", "/srv/fake-github")
	mu       sync.Mutex
	pulls    []pull
	wrong    int
)

type pull struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Head   string `json:"head"`
	Base   string `json:"base"`
	Body   string `json:"body"`
	SHA    string `json:"sha"`
}

func envOr(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func main() {
	if token == "" {
		log.Fatal("FAKE_GITHUB_TOKEN is required")
	}
	if err := seed(); err != nil {
		log.Fatalf("seed repository: %v", err)
	}
	http.HandleFunc("/", route)
	log.Fatal(http.ListenAndServe(":8080", nil))
}

// seed creates the bare repository once, with one commit on main.
func seed() error {
	bare := filepath.Join(dataRoot, "git", owner, repoName+".git")
	if _, err := os.Stat(bare); err == nil {
		return nil
	}
	work := filepath.Join(dataRoot, "seed-work")
	commands := [][]string{
		{"git", "init", "--bare", "-b", "main", bare},
		{"git", "init", "-b", "main", work},
	}
	for _, args := range commands {
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			return fmt.Errorf("%v: %s", err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("# sample app\n"), 0o644); err != nil {
		return err
	}
	steps := [][]string{
		{"git", "-C", work, "add", "README.md"},
		{"git", "-C", work, "-c", "user.name=Seed", "-c", "user.email=seed@example.invalid", "commit", "-m", "Seed the sample app"},
		{"git", "-C", work, "push", bare, "main"},
	}
	for _, args := range steps {
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			return fmt.Errorf("%v: %s", err, out)
		}
	}
	return nil
}

// presentedToken returns the token from a REST Bearer header or from git's Basic password.
func presentedToken(r *http.Request) (string, bool) {
	if value := r.Header.Get("Authorization"); strings.HasPrefix(value, "Bearer ") {
		return strings.TrimPrefix(value, "Bearer "), true
	}
	if _, password, ok := r.BasicAuth(); ok {
		return password, true
	}
	return "", false
}

// authorized checks the request's token. A request with the wrong token is counted,
// so the browser spec can assert that nothing used a bad credential.
func authorized(w http.ResponseWriter, r *http.Request) bool {
	got, ok := presentedToken(r)
	if ok && got == token {
		return true
	}
	if ok {
		mu.Lock()
		wrong++
		mu.Unlock()
	}
	w.Header().Set("WWW-Authenticate", `Basic realm="fake-github"`)
	writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "Bad credentials"})
	return false
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func route(w http.ResponseWriter, r *http.Request) {
	log.Printf("%s %s", r.Method, r.URL.Path)
	switch {
	case r.URL.Path == "/health":
		fmt.Fprintln(w, "ok")
	case r.URL.Path == "/inspect":
		inspect(w)
	case r.URL.Path == "/user":
		if authorized(w, r) {
			writeJSON(w, http.StatusOK, map[string]any{"login": login, "id": 4242, "name": "E2E Fake User"})
		}
	case strings.HasPrefix(r.URL.Path, "/repos/"):
		repos(w, r)
	case strings.HasPrefix(r.URL.Path, gitPath):
		if authorized(w, r) {
			gitBackend(w, r)
		}
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
	}
}

func repos(w http.ResponseWriter, r *http.Request) {
	if !authorized(w, r) {
		return
	}
	prefix := "/repos/" + owner + "/" + repoName
	switch {
	case r.URL.Path == prefix && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{
			"full_name":      owner + "/" + repoName,
			"default_branch": "main",
			"permissions":    map[string]bool{"pull": true, "push": true},
		})
	case r.URL.Path == prefix+"/pulls" && r.Method == http.MethodGet:
		head := r.URL.Query().Get("head")
		writeJSON(w, http.StatusOK, matchingPulls(head))
	case r.URL.Path == prefix+"/pulls" && r.Method == http.MethodPost:
		createPull(w, r)
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
	}
}

// matchingPulls answers GitHub's head filter, written as owner:branch.
func matchingPulls(head string) []map[string]any {
	_, branch, _ := strings.Cut(head, ":")
	mu.Lock()
	defer mu.Unlock()
	result := []map[string]any{}
	for _, item := range pulls {
		if branch == "" || item.Head == branch {
			result = append(result, pullJSON(item))
		}
	}
	return result
}

func pullJSON(item pull) map[string]any {
	return map[string]any{
		"number":   item.Number,
		"state":    "open",
		"title":    item.Title,
		"body":     item.Body,
		"html_url": fmt.Sprintf("https://github.com/%s/%s/pull/%d", owner, repoName, item.Number),
		"head":     map[string]any{"ref": item.Head, "sha": item.SHA},
		"base":     map[string]any{"ref": item.Base, "repo": map[string]string{"full_name": owner + "/" + repoName}},
	}
}

func createPull(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Title string `json:"title"`
		Head  string `json:"head"`
		Base  string `json:"base"`
		Body  string `json:"body"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Head == "" || request.Base == "" {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": "Invalid request"})
		return
	}
	sha, err := refSHA(request.Head)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": "Head branch does not exist"})
		return
	}
	mu.Lock()
	defer mu.Unlock()
	item := pull{Number: len(pulls) + 1, Title: request.Title, Head: request.Head, Base: request.Base, Body: request.Body, SHA: sha}
	pulls = append(pulls, item)
	writeJSON(w, http.StatusCreated, pullJSON(item))
}

func refSHA(branch string) (string, error) {
	out, err := exec.Command("git", "-C", bareRepo(), "rev-parse", "--verify", "refs/heads/"+branch).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func bareRepo() string {
	return filepath.Join(dataRoot, "git", owner, repoName+".git")
}

// inspect reports what reached the fake. It needs no token, so the browser spec can read it.
func inspect(w http.ResponseWriter) {
	out, err := exec.Command("git", "-C", bareRepo(), "for-each-ref", "--format=%(refname:short)", "refs/heads").Output()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"message": "inspection failed"})
		return
	}
	branches := strings.Fields(string(out))
	mu.Lock()
	defer mu.Unlock()
	requests := []map[string]string{}
	for _, item := range pulls {
		requests = append(requests, map[string]string{"head": item.Head, "base": item.Base, "title": item.Title})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"branches":             branches,
		"pull_requests":        requests,
		"wrong_token_requests": wrong,
	})
}

// gitBackend serves smart HTTP through git http-backend. The token was checked already.
func gitBackend(w http.ResponseWriter, r *http.Request) {
	gitBinary, err := exec.LookPath("git")
	if err != nil {
		http.Error(w, "git is not installed", http.StatusInternalServerError)
		return
	}
	handler := cgi.Handler{
		Path: gitBinary,
		Args: []string{"http-backend"},
		Env: []string{
			"GIT_PROJECT_ROOT=" + filepath.Join(dataRoot, "git"),
			"GIT_HTTP_EXPORT_ALL=1",
			"REMOTE_USER=x-access-token",
		},
	}
	handler.ServeHTTP(w, r)
}
