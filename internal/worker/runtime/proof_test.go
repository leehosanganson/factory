package runtime

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProofUpload(t *testing.T) {
	folder := testHandIn(t)
	mustWrite(t, folder.dir()+"/evidence/phone.png", "\x89PNG\r\n\x1a\n", 0600)
	for _, code := range []int{200, 404, 503} {
		calls := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if r.URL.Path != "/v1/worker/attempts/one/proof" {
				t.Error(r.URL.Path)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			w.Write([]byte(`{"status":"recorded"}`))
		}))
		client := &remoteWorkerClient{baseURL: server.URL, secret: "secret", client: server.Client()}
		reply := "| Phone | ![Phone](evidence/phone.png) |"
		var report string
		files := readProof(t.Context(), folder, &report, &reply, func(s string) string { return s })
		warning := client.sendProof(t.Context(), remoteWorkerClaim{Attempt: remoteWorkerAttempt{JobID: "one"}}, files)
		if len(files) != 1 || files[0].Name != "phone.png" {
			t.Fatal("missing picture")
		}
		server.Close()
		if calls != map[int]int{200: 1, 404: 1, 503: 2}[code] || (warning != "") != (code != 200) {
			t.Fatal(code, calls, warning)
		}
	}
}

func TestProofUploadRetriesALostAnswer(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			w.Write([]byte(`{"status":`))
			return
		}
		w.Write([]byte(`{"status":"recorded"}`))
	}))
	defer server.Close()
	client := &remoteWorkerClient{baseURL: server.URL, secret: "secret", client: server.Client()}
	if warning := client.sendProof(t.Context(), remoteWorkerClaim{Attempt: remoteWorkerAttempt{JobID: "one"}}, nil); warning != "" || calls != 2 {
		t.Fatal(calls, warning)
	}
}
