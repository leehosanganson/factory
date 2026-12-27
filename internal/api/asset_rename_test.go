package restapi

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// An approved result can give a page another file name. Its ID still opens it, also after the result is put back.
func TestAnAssetKeepsItsIDWhenAResultRenamesItsFile(t *testing.T) {
	stores := map[string]func(*testing.T) approvalStore{
		"memory": func(t *testing.T) approvalStore { return newTestManager(t, managerConfig(4, 64, 8)) },
		"sqlite": func(t *testing.T) approvalStore {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			store, err := restjobs.OpenSQLiteStore(filepath.Join(dir, "rename.db"), managerConfig(4, 64, 8))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { store.CloseStore() })
			return store
		},
	}
	presses := map[string][2]string{
		"all":     {"keep", ""},
		"rest":    {"keep", `{"skip_pages_with_problems":true}`},
		"factory": {"choose", `{"choice":"factory"}`},
	}
	for storeName, open := range stores {
		for name, press := range presses {
			t.Run(storeName+" "+name, func(t *testing.T) {
				b := newKeepBench(t, open(t))
				b.renamed = `{"done":true,"renamed":[{"from":"plan.md","to":"Trip plan.md"},{"from":"map.png","to":"Route.png"}]}`
				b.restored = `{"done":true,"renamed":[{"from":"Trip plan.md","to":"plan.md"},{"from":"Route.png","to":"map.png"}]}`
				picture := func(file string) string {
					ref := restjobs.AssetRef{Kind: restjobs.AssetPicture, Ref: "plan/" + file}
					return b.h.assetIDs(ref)[ref]
				}
				page, photo := b.h.pageAssetID("plan", "plan.md"), picture("map.png")
				if page == "" || photo == "" {
					t.Fatal("the files have no ID")
				}
				opens := func(id, file string) {
					t.Helper()
					var asset assetResponse
					w := httptest.NewRecorder()
					b.h.ServeAsDashboardOperator(w, httptest.NewRequest(http.MethodGet, "/v1/assets/"+id, nil))
					if w.Code != http.StatusOK {
						t.Fatalf("%s: %d %s", id, w.Code, w.Body)
					}
					decodeStrict(t, w.Body.Bytes(), &asset)
					if asset.File != file {
						t.Fatalf("%s opens %q, want %q", id, asset.File, file)
					}
				}
				job := b.result("admin", "Rename the plan")
				b.must(keepAdmin, job, press[0], press[1], http.StatusOK)
				opens(page, "Trip plan.md")
				opens(photo, "Route.png")
				if b.h.pageAssetID("plan", "Trip plan.md") != page || picture("Route.png") != photo {
					t.Fatal("the renamed files have other IDs")
				}
				// Pressing again moves nothing: a choice answers the same, and a Keep is refused.
				b.press(keepAdmin, job, press[0], press[1])
				opens(page, "Trip plan.md")
				b.must(keepAdmin, job, "restore-before", "", http.StatusOK)
				opens(page, "plan.md")
				opens(photo, "map.png")
			})
		}
	}
}
