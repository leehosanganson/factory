// Command fake-github stands in for GitHub in the end-to-end suite. It serves
// the REST calls Factory makes, git smart HTTP for one seeded repository, and
// an inspection endpoint the browser spec reads. It is test-only and uses the
// Go standard library alone. Only the e2efake build sends Factory here.
package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/cgi"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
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
	Number   int        `json:"number"`
	Title    string     `json:"title"`
	Head     string     `json:"head"`
	Base     string     `json:"base"`
	Body     string     `json:"body"`
	SHA      string     `json:"sha"`
	MergedAt *time.Time `json:"merged_at"`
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
	case strings.HasPrefix(r.URL.Path, "/control/issues"):
		controlIssues(w, r)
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
		query := r.URL.Query()
		writeJSON(w, http.StatusOK, matchingPulls(query.Get("head"), cmp.Or(query.Get("state"), "open")))
	case r.URL.Path == prefix+"/pulls" && r.Method == http.MethodPost:
		createPull(w, r)
	case strings.HasPrefix(r.URL.Path, prefix+"/pulls/"):
		onePull(w, r, strings.Split(strings.TrimPrefix(r.URL.Path, prefix+"/pulls/"), "/"))
	case strings.HasPrefix(r.URL.Path, prefix+"/compare/") && r.Method == http.MethodGet:
		compare(w, strings.TrimPrefix(r.URL.Path, prefix+"/compare/"))
	case r.URL.Path == prefix+"/branches/main" && r.Method == http.MethodGet:
		// Without branch protection there are no required checks to wait for.
		writeJSON(w, http.StatusOK, map[string]any{"name": "main", "protected": false})
	case strings.HasPrefix(r.URL.Path, prefix+"/issues"):
		issues(w, r, prefix+"/issues")
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
	}
}

// matchingPulls answers GitHub's filters: the state, or "all", and the head, written as owner:branch.
func matchingPulls(head, state string) []map[string]any {
	_, branch, _ := strings.Cut(head, ":")
	mu.Lock()
	defer mu.Unlock()
	result := []map[string]any{}
	for _, item := range pulls {
		if branch != "" && item.Head != branch {
			continue
		}
		if found := pullJSON(item); state == "all" || found["state"] == state {
			result = append(result, found)
		}
	}
	return result
}

func pullJSON(item pull) map[string]any {
	repo := map[string]string{"full_name": owner + "/" + repoName}
	sha, state := item.SHA, "open"
	if item.MergedAt != nil {
		state = "closed"
	} else if moved, err := refSHA(item.Head); err == nil {
		// An open pull request follows its branch.
		sha = moved
	}
	base, _ := refSHA(item.Base)
	return map[string]any{
		"number":    item.Number,
		"state":     state,
		"merged":    item.MergedAt != nil,
		"merged_at": item.MergedAt,
		"mergeable": true,
		"title":     item.Title,
		"body":      item.Body,
		"html_url":  fmt.Sprintf("https://github.com/%s/%s/pull/%d", owner, repoName, item.Number),
		"head":      map[string]any{"ref": item.Head, "sha": sha, "repo": repo},
		"base":      map[string]any{"ref": item.Base, "sha": base, "repo": repo},
	}
}

// onePull serves what a correction and an approval need: the pull request, its new text, its reviews (always none) and the merge.
func onePull(w http.ResponseWriter, r *http.Request, parts []string) {
	mu.Lock()
	defer mu.Unlock()
	number, err := strconv.Atoi(parts[0])
	if err != nil || number < 1 || number > len(pulls) {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	item := &pulls[number-1]
	switch action := strings.Join(parts[1:], "/"); {
	case action == "" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, pullJSON(*item))
	case action == "" && r.Method == http.MethodPatch:
		// Only the fields that are sent change, so the stored text is the start.
		request := struct{ Title, Body *string }{&item.Title, &item.Body}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": "invalid body"})
			return
		}
		writeJSON(w, http.StatusOK, pullJSON(*item))
	case action == "reviews" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, []any{})
	case action == "merge" && r.Method == http.MethodPut:
		mergePull(w, r, item)
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
	}
}

// mergePull moves the base to the head, and refuses a head that is not the one the caller checked, as GitHub does.
func mergePull(w http.ResponseWriter, r *http.Request, item *pull) {
	var request struct {
		SHA string `json:"sha"`
	}
	head, err := refSHA(item.Head)
	if json.NewDecoder(r.Body).Decode(&request) != nil || err != nil || item.MergedAt != nil {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"message": "Pull Request is not mergeable"})
		return
	}
	if request.SHA != "" && request.SHA != head {
		writeJSON(w, http.StatusConflict, map[string]string{"message": "Head branch was modified. Review and try the merge again."})
		return
	}
	if out, err := exec.Command("git", "-C", bareRepo(), "update-ref", "refs/heads/"+item.Base, head).CombinedOutput(); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"message": string(out)})
		return
	}
	now := time.Now().UTC()
	item.SHA, item.MergedAt = head, &now
	writeJSON(w, http.StatusOK, map[string]any{"merged": true, "sha": head})
}

// compare says how many commits the head lacks. Factory reads the files only when there are some.
func compare(w http.ResponseWriter, span string) {
	base, head, found := strings.Cut(span, "...")
	out, err := exec.Command("git", "-C", bareRepo(), "rev-list", "--count", "--end-of-options", head+".."+base).Output()
	behind, convErr := strconv.Atoi(strings.TrimSpace(string(out)))
	if !found || err != nil || convErr != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"behind_by": behind, "files": []any{}})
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

// fakeIssue is one issue in the seeded repository. Labels are the exact names on it.
type fakeIssue struct {
	Number    int
	Title     string
	Body      string
	State     string
	Labels    []string
	UpdatedAt time.Time
}

var issueList []fakeIssue

func issueJSON(item fakeIssue) map[string]any {
	labels := []map[string]string{}
	for _, name := range item.Labels {
		labels = append(labels, map[string]string{"name": name})
	}
	return map[string]any{
		"id":         1000 + item.Number,
		"number":     item.Number,
		"title":      item.Title,
		"body":       item.Body,
		"state":      item.State,
		"html_url":   fmt.Sprintf("https://github.com/%s/%s/issues/%d", owner, repoName, item.Number),
		"updated_at": item.UpdatedAt.UTC().Format(time.RFC3339),
		"labels":     labels,
	}
}

// issues serves the issue calls the Controller's poller makes: list by label, read one,
// and remove one label. The caller has already been authorized by repos.
func issues(w http.ResponseWriter, r *http.Request, base string) {
	rest := strings.TrimPrefix(r.URL.Path, base)
	if rest == "" && r.Method == http.MethodGet {
		listIssues(w, r)
		return
	}
	parts := strings.Split(strings.TrimPrefix(rest, "/"), "/")
	number, err := strconv.Atoi(parts[0])
	if strings.HasPrefix(rest, "/") && err == nil && number >= 1 {
		if len(parts) == 1 && r.Method == http.MethodGet {
			getIssue(w, number)
			return
		}
		if len(parts) == 3 && parts[1] == "labels" && r.Method == http.MethodDelete {
			removeLabel(w, number, parts[2])
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
}

func listIssues(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	if page := query.Get("page"); page != "" && page != "1" {
		writeJSON(w, http.StatusOK, []any{})
		return
	}
	state := query.Get("state")
	if state == "" {
		state = "open"
	}
	var wanted []string
	for _, name := range strings.Split(query.Get("labels"), ",") {
		if name != "" {
			wanted = append(wanted, name)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	result := []map[string]any{}
	for _, item := range issueList {
		if state != "all" && item.State != state {
			continue
		}
		if !hasAllLabels(item.Labels, wanted) {
			continue
		}
		result = append(result, issueJSON(item))
	}
	writeJSON(w, http.StatusOK, result)
}

func hasAllLabels(labels, wanted []string) bool {
	for _, name := range wanted {
		found := false
		for _, label := range labels {
			if label == name {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func findIssue(number int) (int, bool) {
	for index, item := range issueList {
		if item.Number == number {
			return index, true
		}
	}
	return 0, false
}

func getIssue(w http.ResponseWriter, number int) {
	mu.Lock()
	defer mu.Unlock()
	index, ok := findIssue(number)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	writeJSON(w, http.StatusOK, issueJSON(issueList[index]))
}

// removeLabel takes one label off an issue, as GitHub's DELETE does. A label the issue
// does not carry answers 404, the same as GitHub.
func removeLabel(w http.ResponseWriter, number int, name string) {
	mu.Lock()
	defer mu.Unlock()
	index, ok := findIssue(number)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	item := &issueList[index]
	kept := []string{}
	found := false
	for _, label := range item.Labels {
		if label == name {
			found = true
			continue
		}
		kept = append(kept, label)
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Label does not exist"})
		return
	}
	item.Labels = kept
	item.UpdatedAt = time.Now()
	result := []map[string]string{}
	for _, label := range kept {
		result = append(result, map[string]string{"name": label})
	}
	writeJSON(w, http.StatusOK, result)
}

// controlIssues lets the browser spec open an issue and read the fake's issue state.
// It is test-only and needs no token; the production image never reaches this fake.
func controlIssues(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/control/issues" {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	mu.Lock()
	defer mu.Unlock()
	switch r.Method {
	case http.MethodPost:
		var request struct {
			Title  string   `json:"title"`
			Body   string   `json:"body"`
			Labels []string `json:"labels"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Title == "" {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": "Invalid request"})
			return
		}
		item := fakeIssue{Number: len(issueList) + 1, Title: request.Title, Body: request.Body, State: "open", Labels: request.Labels, UpdatedAt: time.Now()}
		issueList = append(issueList, item)
		writeJSON(w, http.StatusCreated, issueJSON(item))
	case http.MethodGet:
		result := []map[string]any{}
		for _, item := range issueList {
			result = append(result, issueJSON(item))
		}
		writeJSON(w, http.StatusOK, result)
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
	}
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
	merged, err := filesAt("main")
	requests := []map[string]any{}
	for _, item := range pulls {
		files, filesErr := filesAt(item.Head)
		err = errors.Join(err, filesErr)
		requests = append(requests, map[string]any{"head": item.Head, "base": item.Base, "title": item.Title, "body": item.Body, "merged": item.MergedAt != nil, "files": files})
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"message": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"branches":             branches,
		"main":                 merged,
		"pull_requests":        requests,
		"wrong_token_requests": wrong,
	})
}

// filesAt reads every file of a branch, so a spec can see what was published and what was merged.
func filesAt(branch string) (map[string]string, error) {
	files := map[string]string{}
	names, err := exec.Command("git", "-C", bareRepo(), "ls-tree", "-r", "-z", "--name-only", "refs/heads/"+branch).Output()
	if err != nil {
		return nil, fmt.Errorf("list the files of %s: %w", branch, err)
	}
	for _, name := range strings.FieldsFunc(string(names), func(r rune) bool { return r == 0 }) {
		content, err := exec.Command("git", "-C", bareRepo(), "show", "refs/heads/"+branch+":"+name).Output()
		if err != nil {
			return nil, fmt.Errorf("read %s of %s: %w", name, branch, err)
		}
		files[name] = string(content)
	}
	return files, nil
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
