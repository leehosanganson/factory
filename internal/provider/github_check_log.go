package restprovider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

const (
	// checkLogTail is what stays in memory of a log, and maxCheckLog the most that is read to get there.
	checkLogTail = 64 << 10
	maxCheckLog  = 64 << 20
)

var (
	errCheckLog  = errors.New("GitHub check log is unavailable")
	logTimestamp = regexp.MustCompile(`(?m)^\x{feff}?\d{4}-\d\d-\d\dT[\d:.]+Z ?`)
	logGroups    = regexp.MustCompile(`(?m)^##\[(?:group|endgroup)\].*\n?`)
)

// CheckLog reads the end of the log of a failed check. The text comes from whoever can change the
// project: the caller must clean it and look for secrets before it stores or shows any of it.
func (g *GitHubPublisher) CheckLog(ctx context.Context, repo string, failure restjobs.GitHubFailure) (string, error) {
	if !g.MergeReady() || !ValidRepository(repo) || failure.LogID < 1 {
		return "", errCheckLog
	}
	endpoint := fmt.Sprintf("%s/repos/%s/actions/jobs/%d/logs", g.apiURL, repo, failure.LogID)
	status, message, location, err := g.call(ctx, http.MethodGet, endpoint, nil, new(any))
	if status == http.StatusForbidden && !errors.Is(err, errGitHubThrottle) && strings.Contains(strings.ToLower(message), "resource not accessible") {
		return "", MissingCheckPermission("Actions")
	}
	if status != http.StatusFound || !g.logAddress(location) {
		return "", errCheckLog
	}
	// The address is signed and belongs to a file store, which must never see the GitHub token.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return "", errCheckLog
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return "", errCheckLog
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errCheckLog
	}
	tail, err := readTail(resp.Body)
	if err != nil {
		return "", err
	}
	return failedPart(tail), nil
}

func (g *GitHubPublisher) logAddress(location string) bool {
	to, err := url.Parse(location)
	if err != nil || to.Host == "" || to.User != nil {
		return false
	}
	api, err := url.Parse(g.apiURL)
	return to.Scheme == "https" || err == nil && to.Scheme == api.Scheme && to.Host == api.Host
}

// readTail keeps whole lines from the end. A log that is too long to read to its end has no usable end.
func readTail(body io.Reader) (string, error) {
	var tail []byte
	part, read, dropped := make([]byte, 32<<10), 0, false
	for {
		n, err := body.Read(part)
		read += n
		tail = append(tail, part[:n]...)
		if extra := len(tail) - checkLogTail; extra > 0 {
			tail, dropped = append(tail[:0], tail[extra:]...), true
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || read > maxCheckLog {
			return "", errCheckLog
		}
	}
	text := string(tail)
	if dropped {
		_, text, _ = strings.Cut(text, "\n")
	}
	return text, nil
}

// failedPart ends at the last error, because the clean-up steps after it say nothing about the failure.
func failedPart(text string) string {
	text = logTimestamp.ReplaceAllString(strings.ReplaceAll(text, "\r\n", "\n"), "")
	if at := strings.LastIndex(text, "##[error]"); at >= 0 {
		if end := strings.IndexByte(text[at:], '\n'); end >= 0 {
			text = text[:at+end]
		}
	}
	text = logGroups.ReplaceAllString(text, "")
	return strings.ReplaceAll(text, "##[error]", "Error: ")
}
