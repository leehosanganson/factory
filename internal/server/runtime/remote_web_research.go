package runtime

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
	"github.com/leehosanganson/factory/internal/webresearch"
)

// prepareWebSources saves pages as regular notebook sources and gives the agent
// temporary copies. No error from the search or page data goes into job logs.
func (c *remoteWorkerClient) prepareWebSources(ctx context.Context, root, alias, workdir, jobID, task string, hasSources bool) (names []string, created bool) {
	pages, err := c.research(ctx, webresearch.RequestQuery(task))
	if err != nil || len(pages) == 0 {
		return nil, false
	}
	folder, err := openProjectsFolder(root)
	if err != nil {
		return nil, false
	}
	dir := filepath.Join(workdir, projectsfolder.SourcesWorkDirName)
	// Only reuse a directory we just created for the person's own sources.
	if !hasSources && os.Mkdir(dir, 0o700) != nil {
		return nil, false
	}
	for i, page := range pages {
		if ctx.Err() != nil {
			break
		}
		name, data := projectsfolder.WebSourceName(jobID, i+1), webPageSource(page)
		upload, err := newRemoteClaimID(rand.Reader)
		if err != nil {
			break
		}
		// The 200 KB page text and its header fit in one upload chunk.
		if _, err := folder.AddSource(ctx, alias, projectsfolder.SourceChunk{Upload: upload, File: name, Data: data, Done: true}); err != nil {
			continue
		}
		path := filepath.Join(dir, name)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			continue
		}
		_, writeErr := f.Write(data)
		if err := f.Close(); err != nil || writeErr != nil {
			_ = os.Remove(path)
			continue
		}
		names = append(names, name)
	}
	return names, !hasSources
}

func webPageSource(page webresearch.Page) []byte {
	title := strings.Join(strings.Fields(page.Title), " ")
	if title == "" {
		title = "Web page"
	}
	return []byte(fmt.Sprintf("# %s\n\nURL: %s\n\nRetrieved: %s\n\n%s\n", title, page.URL, page.Retrieved.UTC().Format(time.RFC3339), page.Text))
}
