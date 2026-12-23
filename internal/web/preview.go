package restweb

import (
	"bytes"
	"context"
	"html/template"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/jobs"
)

const previewLimit = 25

type previewJobs interface {
	ListJobs(context.Context, uint64, uint64, int) (restjobs.JobPage, error)
}

type previewAccess interface {
	ProjectAccess(context.Context) (restjobs.ProjectAccessState, error)
}

type previewThreads interface {
	ListThreads(context.Context, uint64, uint64, int) (restjobs.ThreadPage, error)
}

// NewLocalPreview renders only status summaries, and only while every project is open to everyone: it cannot
// tell who reads it. Mount it only on a loopback listener.
func NewLocalPreview(jobs previewJobs, threads previewThreads, access previewAccess) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secureHeaders(w)
		if r.URL.EscapedPath() != "/ui/preview" || r.URL.RawQuery != "" || !previewLocalRequest(r) {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if access == nil {
			http.Error(w, "Preview data unavailable", http.StatusServiceUnavailable)
			return
		}
		if state, err := access.ProjectAccess(ctx); err != nil || !state.AllOpen {
			http.Error(w, "Preview data unavailable", http.StatusServiceUnavailable)
			return
		}
		var data struct {
			Jobs    restjobs.JobPage
			Threads restjobs.ThreadPage
		}
		var err error
		data.Jobs, err = jobs.ListJobs(ctx, 0, 0, previewLimit)
		if err != nil || threads == nil {
			http.Error(w, "Preview data unavailable", http.StatusServiceUnavailable)
			return
		}
		data.Threads, err = threads.ListThreads(ctx, 0, 0, previewLimit)
		if err != nil {
			http.Error(w, "Preview data unavailable", http.StatusServiceUnavailable)
			return
		}
		var body bytes.Buffer
		if err := previewPage.Execute(&body, data); err != nil {
			http.Error(w, "Preview unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(body.Bytes())
	})
}

func previewLocalRequest(r *http.Request) bool {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(peer).IsLoopback() {
		return false
	}
	// The authority check limits browser DNS rebinding. It never grants a principal.
	host := r.Host
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback() || host == "[::1]"
}

var previewPage = template.Must(template.New("local-preview").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Local read-only preview | Factory</title>
  <link rel="stylesheet" href="/ui/assets/dashboard.css">
</head>
<body>
  <header class="topbar"><a class="brand" href="/ui">Factory <span>Sign in</span></a></header>
  <main>
    <div class="welcome"><div>
      <p class="eyebrow">FACTORY / LOCAL ONLY</p>
      <h1>Local read-only preview</h1>
      <p class="muted">View retained Thread and Job status. This page cannot start or change work. Reload to refresh.</p>
    </div></div>
    <section class="panel" aria-labelledby="threads">
      <h2 id="threads">Threads</h2>
      {{range .Threads.Threads}}<div class="thread-row"><code class="job-link">{{.ID}}</code><span class="status {{.Status}}">{{.Status}}</span></div>
      {{else}}<p class="empty">No Threads yet.</p>{{end}}
      {{if .Threads.HasMore}}<p class="muted">Showing the first 25 Threads. Sign in to see more.</p>{{end}}
    </section>
    <section class="panel threads-panel" aria-labelledby="jobs">
      <h2 id="jobs">Jobs</h2>
      {{range .Jobs.Jobs}}<div class="job-row"><code class="job-link">{{.ID}}</code><span class="status {{.Status}}">{{.Status}}</span></div>
      {{else}}<p class="empty">No Jobs yet.</p>{{end}}
      {{if .Jobs.HasMore}}<p class="muted">Showing the first 25 Jobs. Sign in to see more.</p>{{end}}
    </section>
  </main>
</body>
</html>`))
