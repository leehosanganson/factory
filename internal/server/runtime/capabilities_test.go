package runtime

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/hostsandbox"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestCapabilitiesCheckOnlyDeclaredNames(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("HOME", dir)
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	tool := filepath.Join(dir, "local-command")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(dir, "skills", "local-skill")
	if err := os.MkdirAll(skill, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), nil, 0000); err != nil {
		t.Fatal(err)
	}
	h := nativeHarness{adapter: "pi", declarations: []restserver.CapabilityDeclaration{
		{ID: "editor", Kind: "tool", Label: "Editor", Check: "executable", Name: "local-command"},
		{ID: "review", Kind: "skill", Label: "Review", Check: "skill", Name: "local-skill"},
		{ID: "browser", Kind: "tool", Label: "Browser", Check: "declared"},
	}}
	check := func(first, second string) {
		t.Helper()
		items := h.capabilities()
		data, _ := json.Marshal(items)
		if len(items) != 3 || items[0].State != first || items[1].State != second || items[2].State != "reported" || strings.Contains(string(data), "local-") {
			t.Fatalf("unexpected public results %s", data)
		}
	}
	check("available", "available")
	h.host = &hostsandbox.Sandbox{}
	check("unknown", "unknown")
	h.host = nil
	h.sandbox = &sandboxExecutor{}
	check("unknown", "unknown")
	h.sandbox = nil
	if err := os.Remove(tool); err != nil {
		t.Fatal(err)
	}
	check("missing", "available")
	t.Setenv("PATH", ".")
	check("unknown", "available")
}

func TestCapabilitiesOlderController(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "created_agents") {
			t.Error("dropped managed agent support")
		}
		if strings.Contains(string(body), "capabilities") {
			w.WriteHeader(400)
			return
		}
		_, _ = w.Write([]byte(`{"agents":{}}`))
	}))
	defer server.Close()
	c := &remoteWorkerClient{secret: "test-secret", client: server.Client(), baseURL: server.URL, harnessRuns: newHarnessRuns(map[string]nativeHarness{"pi": {adapter: "pi", declarations: []restserver.CapabilityDeclaration{{ID: "tool", Kind: "tool", Label: "Tool", Check: "declared"}}}})}
	for range 2 {
		if err := c.sendAgentReport(context.Background(), c.agentReportLocked(), &restapi.WorkerHarnessReply{}); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 3 {
		t.Fatalf("sent %d reports", calls)
	}
}
