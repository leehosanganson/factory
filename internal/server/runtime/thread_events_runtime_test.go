package runtime

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"testing"
	"time"
)

// A dashboard left open on the board does not hold a shutdown until its timeout.
func TestRunShutdownEndsOpenBoardStreams(t *testing.T) {
	config, key := runtimeFixture(t)
	listening := make(chan net.Listener, 1)
	ctx, stopServer := context.WithCancel(context.Background())
	defer stopServer()
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, config, runtimeOptions{
			ResultsBase: testResultsBase(t), ShutdownTimeout: 20 * time.Second,
			Listen: func(network, address string) (net.Listener, error) {
				listener, err := net.Listen(network, "127.0.0.1:0")
				if err == nil {
					listening <- listener
				}
				return listener, err
			},
		})
	}()
	var listener net.Listener
	select {
	case listener = <-listening:
	case err := <-done:
		t.Fatalf("server exited before listener startup: %v", err)
	case <-time.After(serverWait):
		t.Fatal("server did not start a listener")
	}
	base := "http://" + listener.Addr().String()
	waitForStatus(t, base+"/readyz", http.StatusOK)
	request, err := http.NewRequest(http.MethodGet, base+"/v1/threads/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+key)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if line, _ := bufio.NewReader(response.Body).ReadString('\n'); line != "event: ready\n" {
		t.Fatalf("stream = %d %q, want a ready event", response.StatusCode, line)
	}
	stopServer()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("shutdown with an open stream: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("an open stream held the shutdown")
	}
}
