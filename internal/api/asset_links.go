package restapi

import (
	"context"
	"errors"
	"slices"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// Both ends must be in the reader's project list. In particular, numbers in
// Markdown are untrusted: a guessed ID must not add a line or affect a count.
func visibleLinks(ctx context.Context, person viewer, list assetList, pages map[string]notebookFiles) (assetList, error) {
	visible := make(map[string]bool, len(list.Assets))
	files := map[string]string{}
	for _, row := range list.Assets {
		visible[row.AssetID] = true
		if row.File != "" {
			files[row.Project+"/"+row.File] = row.AssetID
		}
	}
	for i, row := range list.Assets {
		if err := ctx.Err(); err != nil {
			return assetList{}, err
		}
		add := func(number int64) bool {
			id := assetID(number)
			if visible[id] && id != row.AssetID && !slices.Contains(list.Assets[i].Links, id) {
				list.Assets[i].Links = append(list.Assets[i].Links, id)
			}
			return true
		}
		switch row.Kind {
		case restjobs.AssetPage:
			book := pages[row.Project]
			for _, number := range book.AssetLinks[row.File] {
				add(number)
			}
			for _, page := range book.Pages {
				if page.File != row.File {
					continue
				}
				for _, file := range page.Links {
					if number, ok := assetNumber(files[row.Project+"/"+file]); ok {
						add(number)
					}
				}
				break
			}
		case restjobs.AssetTicket:
			snapshot, _, err := person.Thread(row.ID)
			if errors.Is(err, restjobs.ErrNotFound) {
				delete(visible, row.AssetID)
				continue
			}
			if err != nil {
				return assetList{}, err
			}
			entries, err := assetEntries(ctx, person, snapshot)
			if err != nil {
				return assetList{}, err
			}
			for _, entry := range entries {
				restjobs.VisitAssetLinks(entry.Body, add)
			}
			stored, err := person.threadAssets(ctx, snapshot)
			if err != nil {
				return assetList{}, err
			}
			for _, asset := range stored {
				if asset.Origin == restjobs.ThreadAssetPerson {
					add(asset.Number)
				}
			}
		}
	}
	list.Assets = slices.DeleteFunc(list.Assets, func(row assetRow) bool { return !visible[row.AssetID] })
	for i, row := range list.Assets {
		list.Assets[i].Links = slices.DeleteFunc(row.Links, func(id string) bool { return !visible[id] })
	}
	return list, nil
}
