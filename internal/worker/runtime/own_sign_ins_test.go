//go:build linux

package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/sandbox"
	"github.com/leehosanganson/factory/internal/secretscan"
)

const madeUpSignIn = "made-up-sign-in+of/the-worker=="

func hide(client *remoteWorkerClient, text string) string {
	return redactAttemptSecrets(text, client, remoteWorkerClaim{})
}

func testHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return home
}

func TestOwnSignInOfEachAgent(t *testing.T) {
	check := func(t *testing.T, client *remoteWorkerClient) {
		t.Helper()
		quoted, _ := json.Marshal(madeUpSignIn)
		for _, form := range []string{madeUpSignIn, string(quoted), url.QueryEscape(madeUpSignIn), madeUpSignIn[:len(madeUpSignIn)-3]} {
			got := hide(client, "before "+form+" after")
			if want := "before [redacted] after"; strings.ReplaceAll(got, `"`, "") != want {
				t.Errorf("%q stayed in %q", form, got)
			}
		}
	}
	for _, name := range []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "CODEX_API_KEY", "GEMINI_API_KEY", "OPENAI_API_KEY"} {
		t.Run(name, func(t *testing.T) {
			testHome(t)
			t.Setenv(name, madeUpSignIn)
			check(t, &remoteWorkerClient{})
		})
	}
	t.Run("a variable for the Docker sandbox", func(t *testing.T) {
		testHome(t)
		t.Setenv("MADE_UP_LOGIN", madeUpSignIn)
		check(t, &remoteWorkerClient{sandbox: &sandboxExecutor{logins: map[string][]string{"claude": {"MADE_UP_LOGIN"}}}})
	})
	for _, tc := range []struct{ name, variable, home, file, content string }{
		{"claude", "CLAUDE_CONFIG_DIR", ".claude", ".credentials.json", `{"claudeAiOauth":{"accessToken":"%s"}}`},
		{"claude refresh", "CLAUDE_CONFIG_DIR", ".claude", ".credentials.json", `{"claudeAiOauth":{"refreshToken":"%s","expiresAt":1}}`},
		{"claude tool", "CLAUDE_CONFIG_DIR", ".claude", ".credentials.json", `{"mcpOAuth":{"a.b|1":{"accessToken":"%s"}}}`},
		{"claude key", "CLAUDE_CONFIG_DIR", "", ".claude.json", `{"primaryApiKey":"%s"}`},
		{"codex key", "CODEX_HOME", ".codex", "auth.json", `{"OPENAI_API_KEY":"%s","tokens":null}`},
		{"codex", "CODEX_HOME", ".codex", "auth.json", `{"OPENAI_API_KEY":null,"tokens":{"access_token":"%s"}}`},
		{"codex refresh", "CODEX_HOME", ".codex", "auth.json", `{"tokens":{"refresh_token":"%s"}}`},
		{"pi", "PI_CODING_AGENT_DIR", ".pi/agent", "auth.json", `{"some":{"type":"oauth","access":"%s"}}`},
		{"pi key", "PI_CODING_AGENT_DIR", ".pi/agent", "auth.json", `{"some":{"type":"api_key","key":"%s"}}`},
		{"pi model", "PI_CODING_AGENT_DIR", ".pi/agent", "models.json", `{"providers":{"some":{"apiKey":"%s"}}}`},
		{"opencode", "XDG_DATA_HOME", ".local/share", "opencode/auth.json", `{"some":{"type":"api","key":"%s"}}`},
		{"opencode refresh", "XDG_DATA_HOME", ".local/share", "opencode/auth.json", `{"some":{"type":"oauth","refresh":"%s"}}`},
		{"gemini", "GEMINI_CLI_HOME", "", ".gemini/oauth_creds.json", `{"access_token":"%s"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := fmt.Sprintf(tc.content, madeUpSignIn)
			mustWrite(t, filepath.Join(testHome(t), tc.home, tc.file), content, 0o600)
			check(t, &remoteWorkerClient{})
			testHome(t)
			other := t.TempDir()
			t.Setenv(tc.variable, other)
			mustWrite(t, filepath.Join(other, tc.file), content, 0o600)
			check(t, &remoteWorkerClient{})
		})
	}
}

func TestOwnSignInRenewed(t *testing.T) {
	file := filepath.Join(testHome(t), ".claude/.credentials.json")
	values := []string{"made-up-first-access-token", "made-up-second-access-token", "made-up-third-access-token"}
	save := func(value string) { mustWrite(t, file, `{"claudeAiOauth":{"accessToken":"`+value+`"}}`, 0o600) }
	save(values[0])
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	beat := make(chan struct{})
	client := &remoteWorkerClient{secret: "unused-test-value", baseURL: "http://controller.test", client: &http.Client{Transport: handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case beat <- struct{}{}:
		case <-r.Context().Done():
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"cancellation_requested":false}`))
	})}}}
	done := monitorRemoteAttempt(ctx, cancel, client, remoteWorkerAttempt{JobID: "job", Generation: 1}, time.Millisecond, time.Minute)
	<-beat
	for _, value := range values[1:] {
		save(value)
		<-beat // this one may have started before the change
		<-beat
	}
	cancel(nil)
	<-done
	for _, state := range []string{"renewed", "broken", "missing"} {
		switch state {
		case "broken":
			mustWrite(t, file, `{"claudeAiOauth":{"accessToken":"made-up`, 0o600)
		case "missing":
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
		}
		if got := hide(client, strings.Join(values, " ")); got != "[redacted] [redacted] [redacted]" {
			t.Errorf("%s: %q", state, got)
		}
	}
}

func TestOwnSignInLeavesOrdinaryText(t *testing.T) {
	home := testHome(t)
	t.Setenv("ANTHROPIC_API_KEY", "fifteen-letters")
	mustWrite(t, filepath.Join(home, ".claude/.credentials.json"), `{"claudeAiOauth":{"accessToken":"`+"sk-ant-oat01-"+strings.Repeat("Ab1", 20)+`","refreshToken":"short","subscriptionType":"a-long-subscription-name"}}`, 0o600)
	mustWrite(t, filepath.Join(home, ".claude.json"), `{"oauthAccount":{"emailAddress":"someone@example.invalid"}}`, 0o600)
	mustWrite(t, filepath.Join(home, ".codex/auth.json"), `{"tokens":{"id_token":"eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCJ9.`+strings.Repeat("Cd2", 20)+`","account_id":"a-long-account-number"}}`, 0o600)
	mustWrite(t, filepath.Join(home, ".pi/agent/auth.json"), `{"a":{"key":"ANTHROPIC_API_KEY"},"b":{"key":"!read-the-key-with-this"},"c":{"key":"$SOME_LONG_VARIABLE"},"d":{"key":"several words that are no key"}}`, 0o600)
	text := "Set ANTHROPIC_API_KEY or $SOME_LONG_VARIABLE; fifteen-letters is short. Tokens start with sk-ant-oat01- or eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCJ9. " +
		"someone@example.invalid has a-long-subscription-name and a-long-account-number, several words that are no key, !read-the-key-with-this."
	client := &remoteWorkerClient{}
	if got := hide(client, text); got != text {
		t.Errorf("changed to %q", got)
	}
	if got := hide(client, "sk-ant-oat01-"+strings.Repeat("Ab1", 20)+" eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCJ9."+strings.Repeat("Cd2", 20)); got != "[redacted] [redacted]" {
		t.Errorf("kept %q", got)
	}
}

// Tokens of one service often start with the same text, also the old and the renewed one.
func TestOwnSignInsThatStartAlike(t *testing.T) {
	first, second := "eyJhbGciOiJub25lIn0."+strings.Repeat("Same", 20)+"first-end", "eyJhbGciOiJub25lIn0."+strings.Repeat("Same", 20)+"second-end"
	mustWrite(t, filepath.Join(testHome(t), ".codex/auth.json"), `{"tokens":{"id_token":"`+first+`","access_token":"`+second+`"}}`, 0o600)
	if got := hide(&remoteWorkerClient{}, first+" "+second+" "+second[:len(second)-4]); got != "[redacted] [redacted] [redacted]" {
		t.Errorf("kept %q", got)
	}
}

// A file that cannot be read must neither stop a job, nor wait, nor show in the log.
func TestOwnSignInUnreadableFile(t *testing.T) {
	logged := captureLog(t)
	for name, make := range map[string]func(string) error{
		"broken":    func(path string) error { return os.WriteFile(path, []byte(`{"tokens":`+madeUpSignIn), 0o600) },
		"wrong":     func(path string) error { return os.WriteFile(path, []byte(`{"tokens":["`+madeUpSignIn+`"]}`), 0o600) },
		"folder":    func(path string) error { return os.Mkdir(path, 0o700) },
		"pipe":      func(path string) error { return syscall.Mkfifo(path, 0o600) },
		"too large": func(path string) error { return os.WriteFile(path, bytes.Repeat([]byte(" "), maxSignInFile+1), 0o600) },
		"missing":   func(string) error { return nil },
	} {
		dir := filepath.Join(testHome(t), ".codex")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := make(filepath.Join(dir, "auth.json")); err != nil {
			t.Fatal(err)
		}
		if got := hide(&remoteWorkerClient{}, "an ordinary reply"); got != "an ordinary reply" {
			t.Errorf("%s: %q", name, got)
		}
	}
	if logged.Len() > 0 {
		t.Errorf("logged %q", logged)
	}
}

func TestOwnSignInPrintedInTwoPieces(t *testing.T) {
	testHome(t)
	t.Setenv("CODEX_API_KEY", madeUpSignIn)
	client := &remoteWorkerClient{}
	plan := configuredCheckPlan([][]string{{"sh", "-c", "printf 'key %s' '" + madeUpSignIn[:14] + "'; sleep 0.1; echo '" + madeUpSignIn[14:] + "'"}})
	plan.redact = func(text string) string { return hide(client, text) }
	evidence, err := runRemoteCheckPlan(t.Context(), t.TempDir(), plan, t.TempDir())
	if err != nil || evidence.Checks[0].Output != "key [redacted]" {
		t.Errorf("printed %q, %v", evidence.Checks[0].Output, err)
	}
}

func TestOwnSignInInTheResultOfARun(t *testing.T) {
	testHome(t)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", madeUpSignIn)
	name := "made-up-sign-in+of"
	t.Setenv("CODEX_API_KEY", name)
	root := resolvedTempDir(t)
	initE2ERepository(t, root)
	controller := &agentGitController{delivery: true}
	agent := scriptAgent{script: "echo 'login " + madeUpSignIn + "' | tee draft.txt; echo safe > keep.txt; echo named > '" + name + ".txt'"}
	runScriptAttempt(t, controller, 0, agent, []string{"cat", "draft.txt"}, root, resolvedTempDir(t), nil)
	evidence := controller.finished.Evidence
	if controller.finished.Status != restjobs.StatusSucceeded || evidence.Reply != "done login [redacted]" || evidence.Checks[0].Output != "login [redacted]" {
		t.Errorf("%s: reply %q, check %+v", controller.finished.Status, evidence.Reply, evidence.Checks)
	}
	if paths := changedPaths(evidence.Changes); !strings.Contains(paths, "[redacted].txt") || !strings.Contains(paths, "draft.txt") || !restjobs.ValidChangedFiles(evidence.Changes, false) {
		t.Errorf("changes %+v", evidence.Changes)
	}
	if !strings.Contains(controller.finishBody, "login [redacted]") || strings.Contains(controller.finishBody, name) {
		t.Errorf("finished with %s", controller.finishBody)
	}
	if !strings.Contains(controller.zipped, "keep.txt") || strings.Contains(controller.zipped, name) {
		t.Errorf("download holds %q", controller.zipped)
	}
}

func TestOwnSignInInAQuestion(t *testing.T) {
	testHome(t)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", madeUpSignIn)
	root := resolvedTempDir(t)
	initE2ERepository(t, root)
	controller := &agentGitController{}
	runScriptAttempt(t, controller, 0, scriptAgent{script: "echo; echo 'FACTORY-ASK-NONCE: May I use " + madeUpSignIn + "?'"}, []string{"true"}, root, resolvedTempDir(t), nil)
	if controller.finished.Evidence.AwaitingAnswer == nil || !strings.Contains(controller.finishBody, "May I use [redacted]?") || strings.Contains(controller.finishBody, madeUpSignIn) {
		t.Errorf("finished with %s", controller.finishBody)
	}
}

func TestOwnSignInInAPullRequest(t *testing.T) {
	testHome(t)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", madeUpSignIn)
	for _, file := range []string{"safe", "login " + madeUpSignIn} {
		root, publisher := resolvedTempDir(t), &remotePublisherFake{}
		initE2ERepository(t, root)
		controller := &agentGitController{delivery: true, secretCheck: true}
		agent := runnerFunc(func(task harness.Task) error {
			mustWrite(t, filepath.Join(task.WorkDir, "draft.txt"), file, 0o600)
			return os.WriteFile(filepath.Join(task.HandInDir, sandbox.PullRequestFile), []byte("fix: sign in\n\nUses "+madeUpSignIn+"."), 0o600)
		})
		runScriptAttempt(t, controller, 0, agent, []string{"true"}, root, resolvedTempDir(t), publisher)
		if file == "safe" {
			if publisher.calls != 1 || !strings.Contains(publisher.last.Summary, "Uses [redacted].") {
				t.Errorf("%d pull requests, %s: %s", publisher.calls, controller.finished.Evidence.Failure, publisher.last.Summary)
			}
			continue
		}
		publication := controller.finished.Publication
		if publisher.calls != 0 || controller.finished.Evidence.Failure != restjobs.FailureSecret || publication == nil || publication.Held == nil || publication.Held.Total != 1 || publication.Held.Findings[0].Path != "draft.txt" {
			t.Errorf("%d pushes, finished with %s", publisher.calls, controller.finishBody)
		}
		if strings.Contains(controller.finishBody+controller.zipped, madeUpSignIn) {
			t.Error("the report of a held change holds the value")
		}
	}
}

func TestOwnSignInInAComment(t *testing.T) {
	p := newReplyProject(t)
	testHome(t)
	t.Setenv("CODEX_API_KEY", madeUpSignIn)
	script := codexReply + "say 'Login " + madeUpSignIn + "'"
	if got := p.reply(script, "").Evidence.Reply; got != "Login [redacted]" {
		t.Errorf("in a project: %q", got)
	}
	got, err := runThreadReply(t.Context(), &remoteWorkerClient{}, scriptAgent{script: "printf '%03980d %s' 0 '" + madeUpSignIn + "'"}, remoteWorkerClaim{}, 8000)
	if err != nil || got.Text != "done "+strings.Repeat("0", 3980)+" [redacted]" {
		t.Errorf("from text alone: %q, %v", got.Text[max(0, len(got.Text)-60):], err)
	}
}

func TestOwnSignInInAReturnedFile(t *testing.T) {
	testHome(t)
	t.Setenv("GEMINI_API_KEY", madeUpSignIn)
	claim := remoteWorkerClaim{HandIn: true, ReturnFiles: true, Attempt: remoteWorkerAttempt{JobID: "job"}}
	folder := prepareHandIn(claim, t.TempDir(), false)
	mustWrite(t, filepath.Join(folder.dir(), "files/login.txt"), "login "+madeUpSignIn, 0o600)
	var sent []restjobs.FilePiece
	client := &remoteWorkerClient{secret: "unused-test-value", baseURL: "http://controller.test", client: &http.Client{Transport: handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var piece restjobs.FilePiece
		if err := json.NewDecoder(r.Body).Decode(&piece); err != nil {
			t.Error(err)
		}
		sent = append(sent, piece)
		w.WriteHeader(http.StatusNoContent)
	})}}}
	folder.uploadFiles(t.Context(), client, claim)
	if len(sent) != 1 || sent[0].Refusal != "Contains a private key or token." || len(sent[0].Data) > 0 {
		t.Errorf("sent %+v", sent)
	}
}

func TestOwnSignInInANote(t *testing.T) {
	testHome(t)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "made-up-sign-in-of-the-worker")
	var changes []restjobs.ProposedNote
	client := notesClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in restjobs.NoteResult
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		if in.Change != nil {
			changes = append(changes, *in.Change)
		}
		w.Header().Set("Content-Type", "application/json")
		if filepath.Base(r.URL.Path) == "notes" {
			_ = json.NewEncoder(w).Encode(restapi.WorkerNotes{Pages: []restapi.WorkerPage{{ID: "1", Version: 1, Path: "pages/old.md", Text: []byte("old")}}})
			return
		}
		_, _ = w.Write([]byte(`{"accepted":true}`))
	}))
	result, err := client.withWorkingNotes(t.Context(), remoteWorkerAttempt{JobID: "job"}, t.TempDir(), func(dir string, _ *sandbox.NoteReport) error {
		mustWrite(t, filepath.Join(dir, "pages/old.md"), "login made-up-sign-in-of-the-worker", 0o600)
		mustWrite(t, filepath.Join(dir, "pages/made-up-sign-in-of-the-worker.md"), "named", 0o600)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || string(changes[0].Text) != "login [redacted]" {
		t.Errorf("sent %+v", changes)
	}
	// A whole note is not cut, so another token that only starts like the Worker's own stays as it is.
	start := "eyJhbGciOiJub25lIn0." + strings.Repeat("Same", 10)
	t.Setenv("CODEX_API_KEY", start+"own-end")
	changes = nil
	note := "example " + start + "other-end\n"
	if _, err = client.withWorkingNotes(t.Context(), remoteWorkerAttempt{JobID: "job"}, t.TempDir(), func(dir string, _ *sandbox.NoteReport) error {
		mustWrite(t, filepath.Join(dir, "pages/old.md"), note, 0o600)
		mustWrite(t, filepath.Join(dir, "pages/own.md"), start+"own-end", 0o600)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sent := map[string]string{}
	for _, change := range changes {
		sent[change.Path] = string(change.Text)
	}
	// A note that was there has an ID in place of a path.
	if len(sent) != 2 || sent[""] != note || sent["pages/own.md"] != "[redacted]" {
		t.Errorf("sent %q", sent)
	}
	if got := result.warning(client, remoteWorkerClaim{}); !strings.Contains(got, "[redacted]") || strings.Contains(got, "made-up") {
		t.Errorf("warned %q", got)
	}
}

func TestOwnSignInInARemovedLine(t *testing.T) {
	testHome(t)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", madeUpSignIn)
	root, publisher := resolvedTempDir(t), &remotePublisherFake{}
	initE2ERepository(t, root)
	mustWrite(t, filepath.Join(root, "draft.txt"), "login "+madeUpSignIn+"\nkept\n", 0o600)
	folderTestGit(t, root, "add", "--all")
	folderTestGit(t, root, "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-qm", "Draft")
	controller := &agentGitController{delivery: true, secretCheck: true}
	runScriptAttempt(t, controller, 0, scriptAgent{script: "echo kept > draft.txt"}, []string{"true"}, root, resolvedTempDir(t), publisher)
	if publisher.calls != 1 || !strings.Contains(controller.intent, "-login [redacted]") || strings.Contains(controller.intent, madeUpSignIn) {
		t.Errorf("%d pull requests, announced with %s", publisher.calls, controller.intent)
	}
}

// The patch in a download also repeats what a change removes, what stands beside it, and what it copies.
func TestKnownTextInADownload(t *testing.T) {
	for name, tc := range map[string]struct {
		change  string
		leftOut int
		holds   string
	}{
		"a removed line":     {"echo two > login.txt", 1, ""},
		"a line beside it":   {"echo three >> login.txt", 1, ""},
		"a deleted file":     {"rm login.txt", 1, ""},
		"a large file":       {"rm large.txt", 1, ""},
		"a copy":             {"cp login.txt copy.txt", 1, ""},
		"a moved file":       {"mv login.txt moved.txt", 2, ""},
		"a name":             {"rm " + "made-up-sign-in-in-a-name.txt", 1, ""},
		"another file":       {"echo three >> keep.txt; rm gone.txt", 0, "keep.txt"},
		"large, but ok":      {"rm other.txt", 0, "other.txt"},
		"a change beside it": {"rm login.txt; echo three >> keep.txt", 1, "keep.txt"},
	} {
		t.Run(name, func(t *testing.T) {
			root, git := newDownloadTestRepo(t)
			const known = "made-up-sign-in"
			mustWrite(t, filepath.Join(root, "login.txt"), known+"\ntwo\n", 0o600)
			mustWrite(t, filepath.Join(root, known+"-in-a-name.txt"), "named\n", 0o600)
			// The value lies across two of the pieces in which a file is read.
			large := strings.Repeat("x", 64<<10-5)
			mustWrite(t, filepath.Join(root, "large.txt"), large+known+strings.Repeat("x", secretscan.MaxFile), 0o600)
			mustWrite(t, filepath.Join(root, "other.txt"), strings.Repeat("x", secretscan.MaxFile+1), 0o600)
			git("add", "-A")
			git("commit", "-qm", "more")
			if out, err := exec.Command("sh", "-c", "cd '"+root+"' && "+tc.change).CombinedOutput(); err != nil {
				t.Fatal(err, string(out))
			}
			var info copyInfo
			data, err := buildDownload(secretscan.WithKnown(t.Context(), []string{known}), root, "update", &info)
			if err != nil || info.TooLarge || info.LeftOut != tc.leftOut {
				t.Errorf("left out %d, %v", info.LeftOut, err)
			}
			text := unzipText(data)
			if strings.Contains(text, known) || tc.holds == "" && data != nil || !strings.Contains(text, tc.holds) {
				t.Errorf("download holds %.300q", text)
			}
		})
	}
}

func TestOwnSignInThatLooksLikeAVariable(t *testing.T) {
	testHome(t)
	for _, value := range []string{"MADE_UP_VALUE_0123456789", "!made-up-value-0123456789", "$made-up-value-0123456789"} {
		t.Setenv("ANTHROPIC_API_KEY", value)
		if got := hide(&remoteWorkerClient{}, "login "+value); got != "login [redacted]" {
			t.Errorf("kept %q", got)
		}
	}
	mustWrite(t, filepath.Join(testHome(t), ".codex/auth.json"), `{"OPENAI_API_KEY":"MADE_UP_VALUE_IN_A_FILE"}`, 0o600)
	if got := hide(&remoteWorkerClient{}, "login MADE_UP_VALUE_IN_A_FILE"); got != "login [redacted]" {
		t.Errorf("kept %q", got)
	}
}

func TestOwnSignInCutByTheReplyLimit(t *testing.T) {
	p := newReplyProject(t)
	testHome(t)
	t.Setenv("CODEX_API_KEY", madeUpSignIn)
	for n := 1; n < len(madeUpSignIn); n++ {
		want := "Login"
		if n >= ownSecretStart {
			want = "Login [redacted]"
		}
		if got := cleanTaskReply(harness.Reply{Text: "Login " + madeUpSignIn[:n], Truncated: true}, 4096, &remoteWorkerClient{}, remoteWorkerClaim{}); got.Text != want || !got.Truncated {
			t.Errorf("after %d bytes: %+v", n, got)
		}
	}
	if got := cleanTaskReply(harness.Reply{Text: "Login made"}, 4096, &remoteWorkerClient{}, remoteWorkerClaim{}); got.Text != "Login made" {
		t.Errorf("changed a whole reply to %q", got.Text)
	}
	before := strings.Repeat("0", p.config.Limits.HarnessOutputBytes-21)
	evidence := p.reply(codexReply+"say '"+before+" "+madeUpSignIn+"'", "").Evidence
	if strings.Contains(evidence.Reply, "made") || !evidence.ReplyTruncated || !strings.HasPrefix(evidence.Reply, "000") {
		t.Errorf("in a project: %.100q", evidence.Reply[max(0, len(evidence.Reply)-60):])
	}
	got, err := runThreadReply(t.Context(), &remoteWorkerClient{}, cutReply("Login "+madeUpSignIn[:20]), remoteWorkerClaim{}, 8000)
	if err != nil || got.Text != "Login" {
		t.Errorf("from text alone: %q, %v", got.Text, err)
	}
}

type cutReply string

func (r cutReply) Run(context.Context, harness.Task) (harness.Reply, error) {
	return harness.Reply{Text: string(r), Truncated: true}, nil
}

// Signed tokens of one kind start alike, so an example in a file must not count as the Worker's own.
func TestOwnSignInIsNotAnotherTokenInAFile(t *testing.T) {
	testHome(t)
	start := "eyJhbGciOiJub25lIn0." + strings.Repeat("Same", 10)
	t.Setenv("CODEX_API_KEY", start+"own-end")
	client := &remoteWorkerClient{}
	ctx := scanAttempt(t.Context(), client, remoteWorkerClaim{})
	for end, want := range map[string]bool{"own-end": true, "other-end": false} {
		if got, err := secretscan.KnownIn(ctx, strings.NewReader("token "+start+end)); got != want || err != nil {
			t.Errorf("%s in a push or download: %t, %v", end, got, err)
		}
		claim := remoteWorkerClaim{HandIn: true, ReturnFiles: true, Attempt: remoteWorkerAttempt{JobID: "job"}}
		folder := prepareHandIn(claim, t.TempDir(), false)
		mustWrite(t, filepath.Join(folder.dir(), "files/token.txt"), start+end, 0o600)
		var sent restjobs.FilePiece
		client := &remoteWorkerClient{secret: "unused-test-value", baseURL: "http://controller.test", client: &http.Client{Transport: handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
				t.Error(err)
			}
			w.WriteHeader(http.StatusNoContent)
		})}}}
		folder.uploadFiles(t.Context(), client, claim)
		if (sent.Refusal != "") != want {
			t.Errorf("%s in a returned file: %+v", end, sent)
		}
		root, publisher, controller := resolvedTempDir(t), &remotePublisherFake{}, &agentGitController{delivery: true, secretCheck: true}
		initE2ERepository(t, root)
		runScriptAttempt(t, controller, 0, scriptAgent{script: "echo 'token " + start + end + "' > draft.txt"}, []string{"true"}, root, resolvedTempDir(t), publisher)
		if (publisher.calls == 0) != want || (controller.finished.Evidence.Failure == restjobs.FailureSecret) != want {
			t.Errorf("%s in a push: %d pushes, finished with %s", end, publisher.calls, controller.finishBody)
		}
	}
}

// A long run can print a value that was renewed many times since.
func TestOwnSignInsOfADay(t *testing.T) {
	file := filepath.Join(testHome(t), ".codex/auth.json")
	client := &remoteWorkerClient{}
	value := func(n int) string { return fmt.Sprintf("made-up-access-token-%04d", n) }
	for n := range 200 {
		mustWrite(t, file, `{"tokens":{"access_token":"`+value(n)+`"}}`, 0o600)
		client.ownSignInValues()
	}
	for _, n := range []int{0, 100, 199} {
		if got := hide(client, value(n)); got != "[redacted]" {
			t.Errorf("kept %q", got)
		}
	}
	for i := range client.signIns.earlier {
		if left := time.Until(client.signIns.earlier[i].until); left < 24*time.Hour {
			t.Fatalf("forgets a value after %s, before the longest run ends", left)
		}
		client.signIns.earlier[i].until = time.Now().Add(-time.Second)
	}
	client.ownSignInValues()
	if left := len(client.signIns.earlier); left != 0 {
		t.Errorf("still holds %d values", left)
	}
	// At the limit the oldest goes first.
	for n := range maxEarlier {
		client.signIns.earlier = append(client.signIns.earlier, earlierValue{value(1000 + n), time.Now().Add(time.Hour)})
	}
	mustWrite(t, file, `{"tokens":{"access_token":"made-up-newest-access-token"}}`, 0o600)
	for n, want := range map[int]bool{0: false, 1: true, maxEarlier - 1: true} {
		if got := slices.Contains(client.ownSignInValues(), value(1000+n)); got != want {
			t.Errorf("value %d of %d is known: %t", n, maxEarlier, got)
		}
	}
}

// A piece at a cut can share characters with a whole value beside it. Nothing of either may stay.
func TestCutTextBesideAWholeSecret(t *testing.T) {
	first, second := "first-made-up-value-zap", "app-made-up-value-of-it-zap"
	repeats := strings.Repeat("ab", 20) + "-made-up-end"
	secrets := []knownSecret{{first, 12}, {second, 12}, {repeats, 12}}
	for _, secret := range secrets {
		for n := 0; n < len(first); n++ {
			for shared := 0; shared <= 3; shared++ {
				before := first[len(first)-n:]
				if len(before) < shared || !strings.HasPrefix(secret.value, before[len(before)-shared:]) {
					continue
				}
				results := []sandbox.CheckResult{{CheckOutput: sandbox.CheckOutput{Output: before + secret.value[shared:] + " rest", OutputTruncated: true}}}
				hideCutCheckOutput(results, secrets)
				if got := results[0].Output; got != "[redacted] rest" {
					t.Errorf("%q before %q, %d shared: kept %q", before, secret.value, shared, got)
				}
			}
		}
	}
	client := &remoteWorkerClient{secret: first, providerToken: second}
	for _, whole := range []string{first, second} {
		for n := 1; n < 12; n++ {
			for shared := 0; shared <= min(3, n); shared++ {
				if !strings.HasSuffix(whole, second[:shared]) {
					continue
				}
				got := cleanTaskReply(harness.Reply{Text: "Login " + whole + second[shared:n], Truncated: true}, 4096, client, remoteWorkerClaim{})
				if got.Text != "Login [redacted]" {
					t.Errorf("%q and %d bytes, %d shared: kept %q", whole, n, shared, got.Text)
				}
			}
		}
	}
	// What looks like the start of a value can hold the first characters of a whole one.
	if got := hideSecrets("log ab"+repeats+" rest", secrets); got != "log [redacted] rest" {
		t.Errorf("kept %q", got)
	}
}

func TestDownloadNamesWhatItLeavesOut(t *testing.T) {
	const known = "made-up-sign-in"
	token := strings.Join([]string{"ghp_", "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, "")
	for _, unfinished := range []bool{false, true} {
		root, git := newDownloadTestRepo(t)
		mustWrite(t, filepath.Join(root, ".env"), "of another run", 0o600)
		git("add", "-A")
		base := strings.TrimSpace(git("rev-parse", "HEAD"))
		mustWrite(t, filepath.Join(root, "keep.txt"), "changed", 0o600)
		git("rm", "-qf", "--cached", ".env")
		for _, name := range []string{"a-" + known + ".txt", "b-" + token + ".txt", "c\nline.txt"} {
			mustWrite(t, filepath.Join(root, name), known, 0o600)
		}
		for n := range 20 {
			mustWrite(t, filepath.Join(root, fmt.Sprintf("login-%02d.txt", n)), known, 0o600)
		}
		info := copyInfo{Base: base, Unfinished: unfinished}
		data, err := buildDownload(secretscan.WithKnown(t.Context(), []string{known}), root, "update", &info)
		if err != nil {
			t.Fatal(err)
		}
		got := readDownloadZip(t, data)["READ-ME.txt"]
		for _, want := range []string{"   - a-[redacted].txt\n", "   - a file with a name that cannot be shown\n   - a file with a name that cannot be shown\n", "   - login-15.txt\n", fmt.Sprintf("\n   and %d more\n", info.LeftOut-20)} {
			if !strings.Contains(got, want) {
				t.Errorf("unfinished %t: %q is missing in %s", unfinished, want, got)
			}
		}
		if strings.Contains(got, known) || strings.Contains(got, token) || strings.Contains(got, "login-17") || strings.Contains(got, "line.txt") {
			t.Errorf("unfinished %t: %s", unfinished, got)
		}
	}
	// A name from an earlier commit can belong to a run that this person may not open.
	root, git := newDownloadTestRepo(t)
	base := strings.TrimSpace(git("rev-parse", "HEAD"))
	mustWrite(t, filepath.Join(root, "private/.env"), "x", 0o600)
	git("add", "-A")
	git("commit", "-qm", "one")
	git("rm", "-qrf", "private")
	git("commit", "-qm", "two")
	info := copyInfo{Base: base, Commit: strings.TrimSpace(git("rev-parse", "HEAD"))}
	data, err := buildDownload(t.Context(), root, "update", &info)
	if err != nil || info.LeftOut != 1 {
		t.Fatal(info.LeftOut, err)
	}
	if got := readDownloadZip(t, data)["READ-ME.txt"]; !strings.Contains(got, "Some files are not in this copy") || strings.Contains(got, "private") {
		t.Errorf("names a file of an earlier commit: %s", got)
	}
}

func TestHandedInNoteKeepsAnotherToken(t *testing.T) {
	p := newReplyProject(t)
	testHome(t)
	start := "eyJhbGciOiJub25lIn0." + strings.Repeat("Same", 10)
	t.Setenv("CODEX_API_KEY", start+"own-end")
	claim := remoteWorkerClaim{HandIn: true, ProjectReply: &remoteWorkerProjectReply{}, Job: remoteWorkerJob{ID: "00000009-0000-4000-8000-000000000011"}}
	claim.Job.Request.Reply, claim.Job.Request.Task = true, "Write it down"
	want := []string{"note/example.md: " + start + "other-end", "note/own.md: [redacted]"}
	if got := handInFiles(p.run(codexReply+`
in=$(printf '%s' "$prompt" | grep -o '/[^ ]*/hand-in' | head -n 1)
printf '`+start+`other-end' > "$in/notes/example.md"; printf '`+start+`own-end' > "$in/notes/own.md"
say done
`, claim).HandIn); !slices.Equal(got, want) {
		t.Errorf("a reply handed in %q", got)
	}
	root, controller := resolvedTempDir(t), &agentGitController{handIn: true}
	initE2ERepository(t, root)
	agent := runnerFunc(func(task harness.Task) error {
		mustWrite(t, filepath.Join(task.HandInDir, "notes/example.md"), start+"other-end", 0o600)
		mustWrite(t, filepath.Join(task.HandInDir, "notes/own.md"), start+"own-end", 0o600)
		return nil
	})
	runScriptAttempt(t, controller, 0, agent, []string{"true"}, root, resolvedTempDir(t), nil)
	if got := handInFiles(controller.finished.HandIn); !slices.Equal(got, want) {
		t.Errorf("a run handed in %q", got)
	}
}
