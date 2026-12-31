package restapi

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"sync"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// searchPlan says which Workers a search asks.
type searchPlan struct {
	// groups holds the notebooks to ask each Worker for, when several Workers have notebooks.
	groups map[string][]string
	// only is the one Worker that has notebooks. It gets the request unchanged, so older Workers keep working.
	only string
	// partial is true when a Worker has more projects than it could report, so a match there can be missed.
	partial bool
}

func (f *folderRegistry) searchPlan(allowed *[]string) searchPlan {
	plan := searchPlan{groups: map[string][]string{}}
	// Answer before looking at the Workers: someone without notebooks must not learn that others have some.
	if allowed != nil && len(*allowed) == 0 {
		return plan
	}
	if f == nil {
		return searchPlan{}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	several := false
	for _, project := range f.projects {
		if project.Kind != projectsfolder.NotebookKind || project.State != string(projectsfolder.StateReady) {
			continue
		}
		worker, _ := f.holderLocked(project.Name)
		if worker == "" {
			continue
		}
		if plan.only == "" {
			plan.only = worker
		}
		several = several || plan.only != worker
		if allowed == nil || slices.Contains(*allowed, project.Name) {
			plan.groups[worker] = append(plan.groups[worker], project.Name)
		}
	}
	if !several {
		return searchPlan{only: plan.only}
	}
	// Only for someone who may open everything: it would tell others about projects they cannot see.
	plan.partial = allowed == nil && f.truncated
	return plan
}

func (p workerPages) searchGroups(ctx context.Context, asked pageSearchArgs, plan searchPlan) (json.RawMessage, error) {
	groups := plan.groups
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
	joined := projectsfolder.PageSearch{Truncated: plan.partial}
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
