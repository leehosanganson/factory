package runtime

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	restprovider "github.com/leehosanganson/factory/internal/provider"
)

// Let Git speak smart HTTP without putting Worker credentials in the Git
// process or checkout. Close the private endpoint before starting the agent.
func (c *remoteWorkerClient) cloneForReading(ctx context.Context, claim remoteWorkerClaim, path string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	a := claim.Attempt
	identity, _ := json.Marshal(remoteWorkerAttemptRequest{a.Generation, a.OwnerToken, a.WorkerID, a.BootID})
	project := claim.GitHubProject
	prefix := "/" + rand.Text()
	client := *c.client
	client.Timeout = 0
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var read string
		switch {
		case r.Method == "GET" && r.URL.RequestURI() == prefix+"/info/refs?service=git-upload-pack":
			read = "refs"
		case r.Method == "POST" && r.URL.RequestURI() == prefix+"/git-upload-pack":
			read = "pack"
		default:
			http.NotFound(w, r)
			return
		}
		req, err := http.NewRequestWithContext(ctx, "POST", c.baseURL+"/v1/worker/attempts/"+a.JobID+"/checkout", r.Body)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		req.Header.Set("Authorization", "Bearer "+c.secret)
		req.Header.Set("Factory-Attempt", string(identity))
		req.Header.Set("Factory-Git-Read", read)
		req.Header.Set("Factory-Repository", project.Repository)
		res, err := client.Do(req)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			w.WriteHeader(502)
			return
		}
		w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
		_, _ = io.Copy(w, res.Body)
	})}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	if err := restprovider.CloneForReading(ctx, "http://"+listener.Addr().String()+prefix, project.BaseBranch, path); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("cannot read project")
	}
	return nil
}
