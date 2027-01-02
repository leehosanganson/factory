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
	"sync"
	"testing"
	"testing/synctest"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/hostsandbox"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestCapabilitiesCheckOnlyDeclaredNames(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("HOME", dir)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	marker := filepath.Join(dir, "executed")
	t.Setenv("MARKER", marker)
	tool := filepath.Join(dir, "local-command")
	if err := os.WriteFile(tool, []byte("#!/bin/sh\n: > \"$MARKER\"\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(dir, ".pi", "agent", "skills", "local-skill")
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
		items := h.capabilities(t.Context())
		data, _ := json.Marshal(items)
		if len(items) != 3 || items[0].State != first || items[1].State != second || items[2].State != "reported" || strings.Contains(string(data), "local-") {
			t.Fatalf("unexpected public results %s", data)
		}
	}
	check("available", "available")
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("ran the listed executable")
	}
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

func TestCapabilitiesCancelBetweenLookups(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	h := nativeHarness{declarations: []restserver.CapabilityDeclaration{
		{Check: "executable", Name: "git"},
		{Check: "executable", Name: "gh"},
	}, lookPath: func(file string) (string, error) {
		calls++
		cancel()
		return file, nil
	}}
	h.capabilities(ctx)
	if calls != 1 {
		t.Fatalf("got %d lookups, want only the first", calls)
	}
}

func TestCapabilitiesBlockedLookup(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	synctest.Test(t, func(t *testing.T) {
		blocked := make(chan struct{})
		defer close(blocked)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var mu sync.Mutex // guards calls and reports
		calls := 0
		setup := nativeHarness{adapter: "claude", declarations: []restserver.CapabilityDeclaration{{ID: "git", Kind: "tool", Label: "Git", Check: "executable", Name: "git"}}, lookPath: func(file string) (string, error) {
			mu.Lock()
			calls++
			block := calls > 1
			mu.Unlock()
			if block {
				<-blocked
			}
			return file, nil
		}}
		other := setup
		other.lookPath = func(file string) (string, error) { return file, nil }
		var reports [][2]string
		client := &http.Client{Transport: handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var report harnessAgentsReport
			if err := json.NewDecoder(r.Body).Decode(&report); err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			reports = append(reports, [2]string{report.Agents[0].Capabilities[0].State, report.Agents[1].Capabilities[0].State})
			mu.Unlock()
			_, _ = io.WriteString(w, `{"agents":{}}`)
		})}}
		c := &remoteWorkerClient{client: client, secret: "test-secret", baseURL: "https://controller.invalid", harnessRuns: newHarnessRuns(map[string]nativeHarness{"local": setup, "other": other})}
		go c.runHarnessControl(ctx)
		for _, want := range []struct {
			wait    time.Duration
			reports int
			state   string
		}{{7 * time.Second, 4, "available"}, {12 * time.Second, 10, "unknown"}} {
			time.Sleep(want.wait)
			synctest.Wait()
			mu.Lock()
			if calls != 2 || len(reports) != want.reports || reports[len(reports)-1] != [2]string{want.state, "available"} {
				t.Errorf("%d lookups, reports %v; want %d ending in [%s available]", calls, reports, want.reports, want.state)
			}
			mu.Unlock()
		}
	})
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
	c := &remoteWorkerClient{secret: "test-secret", client: server.Client(), baseURL: server.URL, harnessRuns: newHarnessRuns(map[string]nativeHarness{"pi": {executable: "/bin/sh", adapter: "pi", declarations: []restserver.CapabilityDeclaration{{ID: "tool", Kind: "tool", Label: "Tool", Check: "declared"}}}})}
	for range 2 {
		if err := c.sendAgentReport(context.Background(), c.agentReportLocked(), &restapi.WorkerHarnessReply{}); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 3 {
		t.Fatalf("sent %d reports", calls)
	}
}
