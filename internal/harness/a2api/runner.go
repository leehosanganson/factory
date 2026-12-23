// Package a2api provides an experimental, Worker-local A2A 1.0 bridge.
package a2api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"iter"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/leehosanganson/factory/internal/harness"
)

// Runner keeps workspace selection outside the protocol boundary. Each Run has
// its own authenticated endpoint and executes at most one native invocation.
type Runner struct{ Native harness.Runner }

type execution struct {
	native harness.Runner
	task   harness.Task
	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once
	done   chan struct{}
	reply  harness.Reply
	err    error
}

func (e *execution) Execute(_ context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		started := false
		e.once.Do(func() { started = true })
		if !started {
			yield(nil, a2a.ErrUnsupportedOperation)
			return
		}
		defer close(e.done)
		if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) {
			return
		}
		if !yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateWorking, nil), nil) {
			return
		}
		e.reply, e.err = e.native.Run(e.ctx, e.task)
		state := a2a.TaskStateCompleted
		if e.err != nil {
			state = a2a.TaskStateFailed
		}
		if e.ctx.Err() != nil {
			state = a2a.TaskStateCanceled
		}
		if state == a2a.TaskStateCompleted {
			if !yield(a2a.NewArtifactEvent(ec, a2a.NewTextPart(e.reply.Text)), nil) {
				return
			}
		}
		yield(a2a.NewStatusUpdateEvent(ec, state, nil), nil)
	}
}

func (e *execution) Cancel(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		e.cancel()
		select {
		case <-e.done:
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCanceled, nil), nil)
		case <-ctx.Done():
			yield(nil, ctx.Err())
		}
	}
}

func (r Runner) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	if task.TextOnly {
		return harness.Reply{}, harness.ErrTextOnlyUnsupported
	}
	if err := ctx.Err(); err != nil {
		return harness.Reply{}, err
	}
	if r.Native == nil || task.ReplyLimit < 1 {
		return harness.Reply{}, errors.New("invalid A2A execution configuration")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return harness.Reply{}, errors.New("A2A listener unavailable")
	}
	tokenBytes := make([]byte, 32)
	if _, err = rand.Read(tokenBytes); err != nil {
		listener.Close()
		return harness.Reply{}, err
	}
	token := "Bearer " + hex.EncodeToString(tokenBytes)
	nativeCtx, cancel := context.WithCancel(context.Background())
	e := &execution{native: r.Native, task: task, ctx: nativeCtx, cancel: cancel, done: make(chan struct{})}
	endpoint := "http://" + listener.Addr().String()
	card := &a2a.AgentCard{Name: "Factory local Pi bridge", Description: "Single Worker-assigned execution", Version: "0.1.0", SupportedInterfaces: []*a2a.AgentInterface{a2a.NewAgentInterface(endpoint, a2a.TransportProtocolJSONRPC)}, DefaultInputModes: []string{"text/plain"}, DefaultOutputModes: []string{"text/plain"}, Skills: []a2a.AgentSkill{{ID: "assigned-task", Name: "Assigned task", Description: "Execute a Worker-owned task", Tags: []string{"development"}}}}
	mux := http.NewServeMux()
	mux.Handle(a2asrv.WellKnownAgentCardPath, a2asrv.NewStaticAgentCardHandler(card))
	mux.Handle("/", a2asrv.NewJSONRPCHandler(a2asrv.NewHandler(e)))
	handler := mux
	server := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if subtle.ConstantTimeCompare([]byte(req.Header.Get("Authorization")), []byte(token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		req.Body = http.MaxBytesReader(w, req.Body, 1<<20)
		handler.ServeHTTP(w, req)
	})}
	served := make(chan struct{})
	go func() { defer close(served); _ = server.Serve(listener) }()
	defer func() {
		cancel()
		e.once.Do(func() { close(e.done) })
		<-e.done
		server.Close()
		<-served
	}()
	httpClient := &http.Client{Timeout: 5 * time.Second}
	resolved, resolveErr := agentcard.NewResolver(httpClient).Resolve(ctx, endpoint, agentcard.WithRequestHeader("Authorization", token))
	if resolveErr != nil || len(resolved.SupportedInterfaces) != 1 || resolved.SupportedInterfaces[0].ProtocolVersion != "1.0" {
		return harness.Reply{}, errors.New("A2A 1.0 discovery failed")
	}
	transport := a2aclient.NewJSONRPCTransport(endpoint, httpClient)
	defer transport.Destroy()
	params := a2aclient.ServiceParams{}
	// Service credentials are per invocation and never inherited by the harness.
	params.Append("Authorization", token)
	params.Append("A2A-Version", "1.0")
	result, err := transport.SendMessage(ctx, params, &a2a.SendMessageRequest{
		Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(task.Prompt)),
		Config:  &a2a.SendMessageConfig{ReturnImmediately: true},
	})
	if err != nil {
		cancel()
		e.once.Do(func() { close(e.done) })
		<-e.done
		if ctx.Err() != nil {
			return harness.Reply{}, ctx.Err()
		}
		return harness.Reply{}, errors.New("A2A submission failed after native shutdown")
	}
	remote, ok := result.(*a2a.Task)
	if !ok {
		cancel()
		return harness.Reply{}, errors.New("A2A task response required")
	}
	for !remote.Status.State.Terminal() {
		select {
		case <-ctx.Done():
			cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
			_, _ = transport.CancelTask(cleanup, params, &a2a.CancelTaskRequest{ID: remote.ID})
			stop()
			cancel()
			<-e.done
			return harness.Reply{}, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
		remote, err = transport.GetTask(ctx, params, &a2a.GetTaskRequest{ID: remote.ID})
		if err != nil {
			cancel()
			<-e.done
			if ctx.Err() != nil {
				return harness.Reply{}, ctx.Err()
			}
			return harness.Reply{}, errors.New("A2A task lookup failed after native shutdown")
		}
	}
	<-e.done
	if e.err != nil {
		if ctx.Err() != nil {
			return harness.Reply{}, ctx.Err()
		}
		// The Worker starts again without the session when it is gone, so that one reason passes through.
		if errors.Is(e.err, harness.ErrSessionUnavailable) {
			return harness.Reply{}, fmt.Errorf("A2A native %w", harness.ErrSessionUnavailable)
		}
		return harness.Reply{}, errors.New("A2A native execution failed")
	}
	if remote.Status.State != a2a.TaskStateCompleted {
		return harness.Reply{}, errors.New("A2A task did not complete")
	}
	if len(remote.Artifacts) != 1 || len(remote.Artifacts[0].Parts) != 1 {
		return harness.Reply{}, errors.New("A2A reply artifact unavailable")
	}
	text := remote.Artifacts[0].Parts[0].Text()
	if len(text) > task.ReplyLimit {
		return harness.Reply{}, errors.New("A2A reply exceeds limit")
	}
	return harness.Reply{Text: text, Truncated: e.reply.Truncated}, nil
}
