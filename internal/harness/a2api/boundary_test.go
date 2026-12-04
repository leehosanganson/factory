package a2api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/leehosanganson/factory/internal/harness"
)

func TestBoundaryRunnerCanceledBeforeRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var calls atomic.Int32
	native := runnerFunc(func(context.Context, harness.Task) (harness.Reply, error) {
		calls.Add(1)
		return harness.Reply{Text: "must not run"}, nil
	})
	reply, err := (Runner{Native: native}).Run(ctx, harness.Task{Prompt: "task", ReplyLimit: 128})
	if !errors.Is(err, context.Canceled) || reply != (harness.Reply{}) || calls.Load() != 0 {
		t.Fatalf("reply=%+v calls=%d err=%v", reply, calls.Load(), err)
	}
}

func TestBoundaryExecutionRejectsOverlappingAndRepeatedCalls(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	var calls atomic.Int32
	e := &execution{
		native: runnerFunc(func(context.Context, harness.Task) (harness.Reply, error) {
			if calls.Add(1) == 1 {
				close(started)
			}
			select {
			case <-release:
			case <-ctx.Done():
			}
			return harness.Reply{Text: "only reply"}, nil
		}),
		task: harness.Task{Prompt: "task", ReplyLimit: 128},
		ctx:  ctx, cancel: cancel, done: make(chan struct{}),
	}
	ec := &a2asrv.ExecutorContext{TaskID: "first", ContextID: "context", Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("task"))}
	type outcome struct {
		artifacts int
		completed bool
		err       error
	}
	result := make(chan outcome, 1)
	go func() {
		var got outcome
		for event, err := range e.Execute(ctx, ec) {
			if err != nil {
				got.err = err
				continue
			}
			switch v := event.(type) {
			case *a2a.TaskArtifactUpdateEvent:
				got.artifacts++
			case *a2a.TaskStatusUpdateEvent:
				got.completed = v.Status.State == a2a.TaskStateCompleted
			}
		}
		result <- got
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("native did not start")
	}
	reject := func() {
		t.Helper()
		events := 0
		for event, err := range e.Execute(ctx, ec) {
			events++
			if event != nil || !errors.Is(err, a2a.ErrUnsupportedOperation) {
				t.Fatalf("duplicate event=%v err=%v", event, err)
			}
		}
		if events != 1 {
			t.Fatalf("duplicate yielded %d events", events)
		}
	}
	reject()
	select {
	case <-e.done:
		t.Fatal("duplicate closed done while native was running")
	default:
	}
	unblock()
	select {
	case got := <-result:
		if got.err != nil || got.artifacts != 1 || !got.completed {
			t.Fatalf("first execution=%+v", got)
		}
	case <-ctx.Done():
		t.Fatal("first execution did not finish")
	}
	select {
	case <-e.done:
	default:
		t.Fatal("first execution did not close done")
	}
	reject()
	if calls.Load() != 1 {
		t.Fatalf("native calls=%d", calls.Load())
	}
}

func TestBoundarySDKNativeFailureHasNoArtifactOrPrivateError(t *testing.T) {
	const privateReply = "private-native-reply"
	const privateError = "private-native-token/path"
	var calls atomic.Int32
	native := runnerFunc(func(context.Context, harness.Task) (harness.Reply, error) {
		calls.Add(1)
		return harness.Reply{Text: privateReply, Truncated: true}, errors.New(privateError)
	})
	e := newBoundaryExecution(t, native)
	handler := a2asrv.NewJSONRPCHandler(a2asrv.NewHandler(e))
	response := boundaryRequest(t, handler, boundarySendMessage, "1.0")
	var wire struct {
		Result struct {
			Task *a2a.Task `json:"task"`
		} `json:"result"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.Error) != 0 || wire.Result.Task == nil {
		t.Fatalf("unexpected response: %s", response.Body.String())
	}
	task := wire.Result.Task
	if task.Status.State != a2a.TaskStateFailed || len(task.Artifacts) != 0 || calls.Load() != 1 {
		t.Fatalf("task=%+v calls=%d", task, calls.Load())
	}
	for _, private := range []string{privateReply, privateError} {
		if strings.Contains(response.Body.String(), private) {
			t.Fatalf("response exposed %q", private)
		}
	}
	reply, err := (Runner{Native: native}).Run(context.Background(), harness.Task{Prompt: "task", ReplyLimit: 128})
	if err == nil || err.Error() != "A2A native execution failed" || reply != (harness.Reply{}) || calls.Load() != 2 {
		t.Fatalf("reply=%+v calls=%d err=%v", reply, calls.Load(), err)
	}
}

const boundarySendMessage = `{"jsonrpc":"2.0","id":"test","method":"SendMessage","params":{"message":{"messageId":"input","role":"ROLE_USER","parts":[{"text":"task"}]}}}`

func TestBoundarySDKRejectsInvalidRequestsBeforeNative(t *testing.T) {
	tests := []struct {
		name, body, version string
		code                int
	}{
		{"malformed JSON", `{"jsonrpc":`, "1.0", -32700},
		{"wrong JSON-RPC version", strings.Replace(boundarySendMessage, `"2.0"`, `"9.0"`, 1), "1.0", -32600},
		{"legacy method", strings.Replace(boundarySendMessage, "SendMessage", "message/send", 1), "1.0", -32601},
		{"missing A2A version", boundarySendMessage, "", -32009},
		{"unsupported A2A version", boundarySendMessage, "99.0", -32009},
		{"invalid message params", `{"jsonrpc":"2.0","id":"test","method":"SendMessage","params":[]}`, "1.0", -32602},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			e := newBoundaryExecution(t, runnerFunc(func(context.Context, harness.Task) (harness.Reply, error) {
				calls.Add(1)
				return harness.Reply{Text: "unexpected"}, nil
			}))
			handler := a2asrv.NewJSONRPCHandler(a2asrv.NewHandler(e))
			response := boundaryRequest(t, handler, tt.body, tt.version)
			var wire struct {
				Result json.RawMessage `json:"result"`
				Error  *struct {
					Code int `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &wire); err != nil {
				t.Fatal(err)
			}
			if wire.Error == nil || wire.Error.Code != tt.code || len(wire.Result) != 0 || calls.Load() != 0 {
				t.Fatalf("response=%s calls=%d", response.Body.String(), calls.Load())
			}
			select {
			case <-e.done:
				t.Fatal("invalid request consumed execution")
			default:
			}
			valid := boundaryRequest(t, handler, boundarySendMessage, "1.0")
			var success struct {
				Result a2a.StreamResponse `json:"result"`
				Error  json.RawMessage    `json:"error"`
			}
			if err := json.Unmarshal(valid.Body.Bytes(), &success); err != nil {
				t.Fatal(err)
			}
			task, ok := success.Result.Event.(*a2a.Task)
			if !ok || task.Status.State != a2a.TaskStateCompleted || calls.Load() != 1 || len(success.Error) != 0 {
				t.Fatalf("valid request after rejection: %s calls=%d", valid.Body.String(), calls.Load())
			}
		})
	}
}

func newBoundaryExecution(t *testing.T, native harness.Runner) *execution {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return &execution{native: native, task: harness.Task{Prompt: "task", ReplyLimit: 128}, ctx: ctx, cancel: cancel, done: make(chan struct{})}
}

func boundaryRequest(t *testing.T, handler http.Handler, body, version string) *httptest.ResponseRecorder {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	if version != "" {
		req.Header.Set("A2A-Version", version)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if response.Code != http.StatusOK {
		t.Fatalf("HTTP status=%d body=%s", response.Code, response.Body.String())
	}
	return response
}
