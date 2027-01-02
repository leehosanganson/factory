package runtime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
	restweb "github.com/leehosanganson/factory/internal/web"
)

// A picture goes from the browser through the dashboard and the Worker into the folder, and back.
func TestAPictureGoesFromTheBrowserToTheFolderAndBack(t *testing.T) {
	root, notebook, _ := notebookTestFolder(t)
	const secret, token = "0123456789abcdef0123456789abcdef", "road-operator-token"
	private := t.TempDir()
	digest := sha256.Sum256([]byte(token))
	verifier, _ := json.Marshal(map[string]any{"version": 1, "principals": []any{map[string]string{"id": "admin", "token_sha256": hex.EncodeToString(digest[:])}}})
	for name, content := range map[string]string{"key": strings.Repeat("k", 48), "token": string(verifier)} {
		if err := os.WriteFile(filepath.Join(private, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	resolver, err := restserver.LoadPrincipalResolver(restserver.Config{APIKeyFile: filepath.Join(private, "key"), Principals: []restserver.PrincipalConfig{{ID: "admin", Role: "operator", TokenFile: filepath.Join(private, "token"), Enabled: true}}})
	if err != nil {
		t.Fatal(err)
	}
	manager, err := restjobs.NewManager(restjobs.Config{QueueCapacity: 8, MaxConcurrentJobs: 1, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 128})
	if err != nil {
		t.Fatal(err)
	}
	api, err := restapi.New(manager, resolver.APIKey(), restapi.Config{
		MaxRequestBodyBytes: 4096, MaxTaskBytes: 128, RepositoryAliases: map[string]struct{}{"widget": {}}, DashboardOperatorID: "admin",
		Ready:           func() bool { return true },
		RemoteWorkerAPI: &restapi.RemoteWorkerAPIConfig{Secret: []byte(secret), Store: struct{ restapi.RemoteWorkerStore }{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/ui/", restweb.New(api, "admin"))
	mux.Handle("/", api)
	server := httptest.NewServer(mux)
	defer server.Close()

	config := restserver.RemoteWorkerConfig{ControllerBaseURL: server.URL, SharedSecretFile: "/run/worker-secret", WorkerID: "worker-a", Repositories: map[string]string{"widget": "/srv/widget"}, HarnessProfiles: map[string]restserver.RemoteHarnessConfig{"profile": {Executable: "pi", Args: []string{"{system_prompt}", "{task}"}, Repositories: []string{"widget"}}}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "1m", HarnessOutputBytes: 1024}, ProjectsFolder: root}
	client, err := newRemoteWorkerClient(config, []byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	client.bootID = "boot-a"
	// The Controller refuses uploads until the Worker has reported in.
	if _, err := client.notebookSync(t.Context(), notebookSyncRequest{WorkerID: client.workerID, BootID: client.bootID}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		runNotebookSync(ctx, config, client)
	}()
	defer func() {
		cancel()
		<-stopped
	}()

	browser := &http.Client{Timeout: time.Minute}
	var cookie, csrf string
	send := func(method, path, contentType, body string) (*http.Response, []byte) {
		t.Helper()
		request, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Origin", strings.Replace(server.URL, "http:", "https:", 1))
		request.Header.Set("Cookie", cookie)
		request.Header.Set("Content-Type", contentType)
		request.Header.Set("X-CSRF-Token", csrf)
		response, err := browser.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		answer, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return response, answer
	}
	response, answer := send(http.MethodPost, "/ui/login", "application/x-www-form-urlencoded", url.Values{"token": {token}}.Encode())
	var session struct{ CSRF string }
	if json.Unmarshal(answer, &session) != nil || session.CSRF == "" {
		t.Fatalf("login = %d %s", response.StatusCode, answer)
	}
	csrf, cookie = session.CSRF, response.Cookies()[0].Name+"="+response.Cookies()[0].Value

	// Noise does not get smaller, so this is a picture of more than 3 MB.
	noise := image.NewGray(image.Rect(0, 0, 2000, 1700))
	random := rand.New(rand.NewPCG(1, 2))
	for i := range noise.Pix {
		noise.Pix[i] = byte(random.Uint32())
	}
	var drawn bytes.Buffer
	if err := png.Encode(&drawn, noise); err != nil {
		t.Fatal(err)
	}
	content := drawn.Bytes()
	base := "/ui/api/v1/folder/notebooks/" + notebook
	started := time.Now()
	for offset := 0; offset < len(content); offset += projectsfolder.MaxPictureChunkBytes {
		end := min(offset+projectsfolder.MaxPictureChunkBytes, len(content))
		piece, _ := json.Marshal(map[string]any{"upload": pictureUpload, "file": "Kitchen plan.png", "offset": offset, "data": content[offset:end], "done": end == len(content)})
		response, answer = send(http.MethodPost, base+"/pictures", "application/json", string(piece))
		if want := fmt.Sprintf(`{"file":"Kitchen plan.png","size":%d}`, end); response.StatusCode != http.StatusOK || strings.TrimSpace(string(answer)) != want {
			t.Fatalf("piece at %d = %d %s", offset, response.StatusCode, answer)
		}
	}
	took := time.Since(started)
	t.Logf("added %d bytes in %s", len(content), took)
	// The Worker must not wait a second for each of the 14 pieces.
	if took > 10*time.Second {
		t.Errorf("adding took %s", took)
	}
	if saved, err := os.ReadFile(filepath.Join(root, notebook, "pages", "Kitchen plan.png")); err != nil || !bytes.Equal(saved, content) {
		t.Fatalf("the folder does not hold the picture: %v", err)
	}
	response, answer = send(http.MethodGet, base+"/pages", "", "")
	var list struct {
		Pictures []struct {
			AssetID string `json:"asset_id"`
			File    string
			Size    int
		}
	}
	if json.Unmarshal(answer, &list) != nil || len(list.Pictures) != 1 || list.Pictures[0].File != "Kitchen plan.png" || list.Pictures[0].Size != len(content) || list.Pictures[0].AssetID == "" {
		t.Fatalf("pages = %d %s", response.StatusCode, answer)
	}
	for _, name := range []string{"first", "second"} {
		response, answer = timedRead(t, send, base+"/pictures/Kitchen%20plan.png", name)
		if response.StatusCode != http.StatusOK || !bytes.Equal(answer, content) || response.ContentLength != int64(len(content)) {
			t.Fatalf("%s read = %d, %d bytes", name, response.StatusCode, len(answer))
		}
	}
	for name, want := range map[string]string{
		"Content-Type":            "image/png",
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "sandbox; default-src 'none'",
		"Cache-Control":           "no-store",
		"Content-Disposition":     "inline",
	} {
		if got := response.Header.Values(name); len(got) != 1 || got[0] != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func timedRead(t *testing.T, send func(method, path, contentType, body string) (*http.Response, []byte), path, name string) (*http.Response, []byte) {
	t.Helper()
	started := time.Now()
	response, answer := send(http.MethodGet, path, "", "")
	t.Logf("%s read took %s", name, time.Since(started))
	return response, answer
}
