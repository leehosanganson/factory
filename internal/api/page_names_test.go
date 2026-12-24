package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

var humanPageNames = []string{"Opening hours.md", "Café – Plan (2027).md", "100% [draft] #1.md", "日本語.md", "Tom & Jerry's + 50%25.md", "v1..v2.md", "plan.md"}

func TestPathEncodingAllowedOnlyForPageNames(t *testing.T) {
	const pages = "/v1/folder/notebooks/house/pages/"
	allowed := []string{"/v1/jobs", pages + "plan.md", pages + "plan%2Emd", "/v1/folder/notebooks/house/download/Opening%20hours.docx"}
	for _, file := range humanPageNames {
		for _, after := range []string{"", "/links", "/history", "/history/" + strings.Repeat("a", 40) + "/restore", "/live", "/live/events", "/live/comments/pc-1/messages/cm-1"} {
			allowed = append(allowed, pages+url.PathEscape(file)+after, "/ui/api"+pages+url.PathEscape(file)+after)
		}
	}
	const pictures = "/v1/folder/notebooks/house/pictures/"
	const result = "/v1/folder/notebooks/house/results/job-1/pictures/"
	for _, file := range []string{"Kitchen plan.png", "Café – Plan (2027).JPG", "100% [draft] #1.webp", "日本語.gif", "v1..v2.jpeg"} {
		allowed = append(allowed, pictures+url.PathEscape(file), "/ui/api"+pictures+url.PathEscape(file))
		for _, side := range []string{"before/", "after/"} {
			allowed = append(allowed, result+side+url.PathEscape(file), "/ui/api"+result+side+url.PathEscape(file))
		}
	}
	refused := []string{
		result + "after/..%2F..%2Fa.png", result + "%61fter/a.png", result + "after%2Fa.png", result + "after/Opening%20hours.md", result + "Kitchen%20plan.png",
		"/v1/folder/notebooks/house/results/job%2D1/pictures/after/a.png", "/v1/folder/notebooks/house/results/job-1/p%69ctures/after/a.png",
		pictures + "a%2Fb.png", pictures + "..%2Fpages%2Fa.png", pictures + "%2E%2E", pictures + "%2Ehidden.png", pictures + "a%5Cb.png", pictures + "a%00.png",
		pictures + "Opening%20hours.md", pictures + "Kitchen%20plan.svg", pictures + "Cafe%CC%81.png", pictures + "caf%FF.png", pictures + "Kitchen%20plan.png/links",
		pages + "Kitchen%20plan.png", "/v1/folder/notebooks/house/p%69ctures/a.png", "/v1/folder/notebooks/ho%75se/pictures/a.png", "/v1/folder/notebooks/house/pictures%2Fa.png",
		"/v1%2Fjobs", "/v1/j%6Fbs", "/v1/jobs/Opening%20hours.md", pages + "a%2Fb.md", pages + "..%2F..%2Fjobs.md", pages + "a%5Cb.md",
		pages + "%2E%2Emd", pages + "%2E%2E", pages + "a%00.md", pages + "a%0A.md", pages + "-rf%20x.md", pages + "caf%FF.md", pages + "Cafe%CC%81.md",
		"/v1/folder/notebooks/ho%75se/pages/plan.md", "/v1/folder/notebooks/house/p%61ges/plan.md", "/v1/folder/notebooks/house/pages%2Fplan.md",
		pages + "Opening%20hours.md/l%69ve", pages + "Opening%20hours.md/live%2Fevents", pages + "Opening%20hours.md/other",
		"/ui%2Fapi" + pages + "Opening%20hours.md", "/v1/folder/notebooks/house/sources/Opening%20hours.md",
	}
	for want, paths := range map[bool][]string{true: allowed, false: refused} {
		for _, path := range paths {
			address, err := url.Parse("https://factory.example" + path)
			if err != nil {
				t.Fatal(err)
			}
			if got := PathEncodingAllowed(address); got != want {
				t.Errorf("%s: allowed = %t, want %t", path, got, want)
			}
		}
	}
}

// Every route of a page takes its name, and the Worker gets the name as the file has it.
func TestPageRoutesTakeHumanNames(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	for _, file := range humanPageNames {
		page := "/v1/folder/notebooks/plan/pages/" + url.PathEscape(file)
		for _, tc := range []struct{ method, path, body, kind string }{
			{http.MethodGet, page, "", "read_page"},
			{http.MethodPut, page, `{"content":"# Hours\n","base_hash":""}`, "save_page"},
			{http.MethodGet, page + "/links", "", "page_links"},
			{http.MethodGet, page + "/history", "", "history"},
			{http.MethodGet, "/v1/folder/notebooks/plan/download/" + url.PathEscape(strings.TrimSuffix(file, ".md")+".docx"), "", "read_page"},
		} {
			answered := make(chan *httptest.ResponseRecorder, 1)
			go func() { answered <- operatorRequest(handler, tc.method, tc.path, tc.body) }()
			call := awaitNotebookCall(t, handler)
			var args struct {
				Path string `json:"path"`
			}
			if err := json.Unmarshal(call.Args, &args); err != nil || call.Kind != tc.kind || args.Path != "pages/"+file {
				t.Errorf("%s %s reached the Worker as %s %s", tc.method, tc.path, call.Kind, call.Args)
			}
			notebookWorkerSync(handler, notebookResultDTO{ID: call.ID, Code: "not_found", Message: "gone"})
			if response := <-answered; response.Code != http.StatusNotFound {
				t.Errorf("%s %s: status %d %s", tc.method, tc.path, response.Code, response.Body)
			}
		}
	}
	for _, file := range []string{"%2E%2Emd", "-rf.md", "a%2Fb.md", "Upper%3F.md"} {
		if response := operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/plan/pages/"+file, ""); response.Code < 400 || response.Code > 404 {
			t.Errorf("%s: status %d %s", file, response.Code, response.Body)
		}
	}
}

// A Worker of the version before took only lowercase names. Its answer names a rule that is not true any more.
func TestAnEarlierWorkerRefusesAHumanName(t *testing.T) {
	clock := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler := notebookTestHandler(t, &clock)
	notebookWorkerSync(handler)
	for message, want := range map[string]string{earlierPageNameMessage: "worker_outdated", projectsfolder.ErrBadPageName.Error(): "invalid_request"} {
		answered := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			answered <- operatorRequest(handler, http.MethodGet, "/v1/folder/notebooks/plan/pages/Opening%20hours.md", "")
		}()
		call := awaitNotebookCall(t, handler)
		notebookWorkerSync(handler, notebookResultDTO{ID: call.ID, Code: "invalid", Message: message})
		if response := <-answered; !strings.Contains(response.Body.String(), `"code":"`+want+`"`) || (want == "worker_outdated" && strings.Contains(response.Body.String(), "lowercase")) {
			t.Errorf("answer %d %s, want %s", response.Code, response.Body, want)
		}
	}
}

// People edit, comment on and give an agent work on a page with a human name, over HTTP as the browser does.
func TestLivePagesTakeHumanNames(t *testing.T) {
	for _, file := range humanPageNames {
		x := newDelegationHarness(t, "")
		x.pages.pages["plan/pages/"+file] = "Hello world\n"
		live := "/v1/folder/notebooks/plan/pages/" + url.PathEscape(file) + "/live"
		for _, user := range []string{"alice", "admin"} {
			status, _, data := x.send(user, http.MethodGet, live, "", "")
			if status != http.StatusOK {
				t.Fatalf("%s opens %s: %d %s", user, file, status, data)
			}
		}
		_, _, data := x.send("admin", http.MethodGet, live, "", "")
		var opened struct {
			Epoch string `json:"epoch"`
		}
		if err := json.Unmarshal(data, &opened); err != nil {
			t.Fatal(err)
		}
		if status, _, data := x.send("admin", http.MethodPost, live+"/comments", "c-1", commentBody(opened.Epoch, 0, 0, 5, "Nice")); status >= 300 {
			t.Errorf("comment on %s: %d %s", file, status, data)
		}
		body := fmt.Sprintf(`{"page":%q,"target":{"kind":"selection","from":0,"to":5,"rev":0,"quote":"Hello"},"agent":"automatic","instruction":"Say more","result":"suggestions"}`, file)
		delegation := x.delegate("d-1", body)
		if delegation.Page != file || !strings.Contains(x.job(delegation.ID).Request.Task, "Path: pages/"+file+"\n") {
			t.Errorf("the agent was asked about %q: %s", delegation.Page, x.job(delegation.ID).Request.Task)
		}
	}
}
