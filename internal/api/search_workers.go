package restapi

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"sync"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// A nil map keeps the original single-Worker request, including its optional allowlist.
// A non-nil empty map means there is nothing this person can search.
func (f *folderRegistry) searchGroups(allowed *[]string) map[string][]string {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	groups := map[string][]string{}
	var first string
	several := false
	for _, project := range f.projects {
		if project.Kind != projectsfolder.NotebookKind || project.State != string(projectsfolder.StateReady) {
			continue
		}
		worker, _ := f.holderLocked(project.Name)
		if worker == "" {
			continue
		}
		if first == "" {
			first = worker
		}
		several = several || first != worker
		if allowed == nil || slices.Contains(*allowed, project.Name) {
			groups[worker] = append(groups[worker], project.Name)
		}
	}
	if !several && (allowed == nil || len(groups) > 0 || first == "") {
		return nil
	}
	return groups
}

func (p workerPages) searchGroups(ctx context.Context, asked pageSearchArgs, groups map[string][]string) (json.RawMessage, error) {
	limited, cancel := context.WithTimeout(ctx, notebookWaitTimeout)
	defer cancel()
	type reply struct {
		data json.RawMessage
		err  error
	}
	// Stable order also settles ties between matches with the same timestamp.
	workers := slices.Sorted(maps.Keys(groups))
	replies := make([]reply, len(workers))
	var wg sync.WaitGroup
	for i, worker := range workers {
		wg.Go(func() {
			names := groups[worker]
			replies[i].data, replies[i].err = p.callWorker(limited, worker, "search_pages", "", pageSearchArgs{Query: asked.Query, Notebooks: &names})
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var joined projectsfolder.PageSearch
	var failure error
	answered := false
	for i, r := range replies {
		var found projectsfolder.PageSearch
		if r.err != nil {
			failure = r.err
			joined.Truncated = true
			continue
		}
		worker := workers[i]
		names := groups[worker]
		// A report can change while the Worker is reading. Never link to a different copy.
		current := slices.DeleteFunc(names, func(name string) bool {
			holder, _ := p.h.folders.holder(name)
			return holder != worker
		})
		if len(current) == 0 || json.Unmarshal(r.data, &found) != nil {
			joined.Truncated = true
			continue
		}
		answered = true
		// Older Workers may ignore the list. Their limits say nothing about this subset.
		joined.Truncated = joined.Truncated || len(current) != len(names) || found.Truncated || !found.Limited
		for _, page := range found.Results {
			if slices.Contains(current, page.Notebook) {
				joined.Results = append(joined.Results, page)
			}
		}
	}
	if !answered && len(workers) > 0 {
		if limited.Err() != nil {
			return nil, errNotebookTimeout
		}
		if failure != nil {
			return nil, failure
		}
		return nil, errNoNotebookWorker
	}
	answer := projectsfolder.NewPageSearch(asked.Query).Finish(joined)
	answer.Limited = asked.Notebooks != nil
	return json.Marshal(answer)
}
