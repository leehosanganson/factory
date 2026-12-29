package restapi

import (
	"context"
	"errors"
	"slices"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// Keep the ticket page's access and discussion checks after the store's literal
// prefilter. In particular, a teammate cannot read the first request by guessing IDs.
func (v viewer) linkedTickets(ctx context.Context, folders []string, target int64) ([]restjobs.ThreadSummary, map[string][]int64, bool, error) {
	store, err := v.threads()
	if errors.Is(err, errThreadsUnavailable) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	open, err := v.openProjects()
	if err != nil {
		return nil, nil, false, err
	}
	q := restjobs.ThreadLinkQuery{Folders: v.openNames(slices.Clone(folders)), Open: open, Limit: maxListedTickets, Target: target}
	if !v.operator() {
		if v.teammate {
			q.Folders = slices.DeleteFunc(q.Folders, func(folder string) bool { return !v.ReadsProject(folder) })
		} else {
			q.Holder = v.caller.ID
		}
	}
	sources, more, err := store.ThreadLinks(ctx, q)
	if err != nil {
		return nil, nil, false, err
	}
	links := map[string][]int64{}
	var threads []restjobs.ThreadSummary
	for _, s := range sources {
		if err := ctx.Err(); err != nil {
			return nil, nil, false, err
		}
		t := s.Thread
		if !v.readsTicket(s.ThreadSnapshot) || !slices.Contains(folders, restjobs.ThreadRepository(s.ThreadSnapshot)) {
			continue
		}
		seen := map[int64]bool{}
		add := func(n int64) bool {
			if !seen[n] && (target == 0 || target == n) {
				seen[n] = true
				links[t.ID] = append(links[t.ID], n)
			}
			return target == 0 || target != n
		}
		for _, n := range s.Manual {
			add(n)
		}
		if restjobs.HoldsThread(v.caller.ID, t.Submitter, t.Owner) {
			restjobs.VisitAssetLinks(t.Task, add)
		}
		for _, entry := range timeline(s.ThreadSnapshot, s.Entries, nil, v.caller.ID) {
			if target != 0 && seen[target] {
				break
			}
			restjobs.VisitAssetLinks(entry.Body, add)
		}
		if target == 0 || seen[target] {
			threads = append(threads, restjobs.SummarizeThread(s.ThreadSnapshot))
		}
	}
	return threads, links, more, nil
}

// Canvas lines join returned rows only. Incoming sources instead have one
// independently authorized destination, even when it predates the source cap.
func visibleLinks(list assetList, pages map[string]notebookFiles, tickets map[string][]int64) assetList {
	visible := map[string]bool{}
	files := map[string]string{}
	for _, row := range list.Assets {
		visible[row.AssetID] = true
		if row.File != "" {
			files[row.Project+"/"+row.File] = row.AssetID
		}
	}
	for i, row := range list.Assets {
		add := func(id string) {
			if visible[id] && id != row.AssetID && !slices.Contains(list.Assets[i].Links, id) {
				list.Assets[i].Links = append(list.Assets[i].Links, id)
			}
		}
		switch row.Kind {
		case restjobs.AssetPage:
			book := pages[row.Project]
			for _, n := range book.AssetLinks[row.File] {
				add(assetID(n))
			}
			for _, page := range book.Pages {
				if page.File == row.File {
					for _, file := range page.Links {
						add(files[row.Project+"/"+file])
					}
					break
				}
			}
		case restjobs.AssetTicket:
			for _, n := range tickets[row.ID] {
				add(assetID(n))
			}
		}
	}
	return list
}
