package runtime_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/generator"
	"github.com/czen/specmoor/internal/runtime"
)

func TestHolderKeepsDisplacedSnapshotUntilLastLease(t *testing.T) {
	var holder runtime.Holder
	if _, _, ok := holder.Acquire(); ok {
		t.Fatal("empty Holder leased a Snapshot")
	}
	empty := httptest.NewRecorder()
	runtime.NewServer(&holder, nil).Handler.ServeHTTP(empty, httptest.NewRequest(http.MethodGet, "/", nil))
	if empty.Code != 503 || !strings.Contains(empty.Body.String(), "https://specmoor.dev/problems/service-unavailable") {
		t.Fatalf("empty Holder response = %d %s", empty.Code, empty.Body)
	}
	var oldReleases, newReleases, lateReleases atomic.Int32
	old := runtime.NewSnapshot(testContract(t, "old"), nil, func() { oldReleases.Add(1) })
	newer := runtime.NewSnapshot(testContract(t, "new"), nil, func() { newReleases.Add(1) })
	late := runtime.NewSnapshot(testContract(t, "late"), nil, func() { lateReleases.Add(1) })

	if !holder.Swap(old) {
		t.Fatal("initial Snapshot rejected")
	}
	leased, release, ok := holder.Acquire()
	if !ok {
		t.Fatal("initial Snapshot unavailable")
	}
	_, releaseSecond, ok := holder.Acquire()
	if !ok || !holder.Swap(newer) {
		t.Fatal("could not acquire second lease and swap")
	}
	if oldReleases.Load() != 0 {
		t.Fatal("displaced Snapshot released with two active readers")
	}
	if op := leased.Contract().MatchRequest(http.MethodGet, "/sample").Operation; op == nil || op.ID() != "old" {
		t.Fatalf("leased Snapshot = %v, want old Operation", op)
	}
	release()
	release()
	if oldReleases.Load() != 0 {
		t.Fatal("releasing the same lease twice drained the second lease")
	}
	releaseSecond()
	if got := oldReleases.Load(); got != 1 {
		t.Fatalf("old Snapshot released %d times", got)
	}

	active, releaseActive, ok := holder.Acquire()
	if !ok || active != newer {
		t.Fatal("next acquire did not see the new Snapshot")
	}
	holder.Close()
	holder.Close()
	if newReleases.Load() != 0 {
		t.Fatal("Close released a Snapshot with an active reader")
	}
	if _, _, ok := holder.Acquire(); ok || holder.Swap(late) {
		t.Fatal("closed Holder permitted acquisition or swap")
	}
	if lateReleases.Load() != 0 {
		t.Fatal("failed swap transferred ownership")
	}
	late.Close()
	late.Close()
	releaseActive()
	if newReleases.Load() != 1 || lateReleases.Load() != 1 {
		t.Fatalf("releases after close = active %d, late %d", newReleases.Load(), lateReleases.Load())
	}
}

func TestServerGracefullyDrainsActiveRequest(t *testing.T) {
	started := make(chan struct{})
	finish := make(chan struct{})
	allowFinish := sync.OnceFunc(func() { close(finish) })
	t.Cleanup(allowFinish)

	// The evaluator keeps a live request in flight while the listener closes.
	var released atomic.Int32
	holder := &runtime.Holder{}
	t.Cleanup(holder.Close)
	holder.Swap(runtime.NewSnapshot(testContract(t, "sample"), func(r *http.Request, _ contract.RequestMatch, _ []byte, _ generator.Preference) runtime.Response {
		close(started)
		<-finish
		if r.Context().Err() != nil {
			return runtime.Response{Status: 500}
		}
		return runtime.Response{Status: 200, Body: []byte("drained")}
	}, func() { released.Add(1) }))

	server := runtime.NewServer(holder, nil)
	if server.ReadHeaderTimeout != 5*time.Second || server.ReadTimeout != 30*time.Second ||
		server.WriteTimeout != 30*time.Second || server.IdleTimeout != 60*time.Second {
		t.Fatalf("unexpected server timeouts %v %v %v %v", server.ReadHeaderTimeout, server.ReadTimeout, server.WriteTimeout, server.IdleTimeout)
	}
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener := &trackedListener{Listener: raw, closed: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() {
		err := server.Run(ctx, listener, nil)
		holder.Close()
		done <- err
	}()

	type result struct {
		status int
		body   string
		err    error
	}
	response := make(chan result, 1)
	go func() {
		client := &http.Client{Timeout: 5 * time.Second}
		resp, err := client.Get("http://" + listener.Addr().String() + "/sample")
		if err != nil {
			response <- result{err: err}
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		response <- result{status: resp.StatusCode, body: string(body), err: err}
	}()
	waitSignal(t, started, "handler entry")
	cancel()
	waitSignal(t, listener.closed, "listener close")
	select {
	case err := <-done:
		t.Fatalf("server returned with an active handler: %v", err)
	default:
	}
	if released.Load() != 0 {
		t.Fatal("Snapshot released before the active handler drained")
	}

	allowFinish()
	select {
	case got := <-response:
		if got.err != nil || got.status != http.StatusOK || got.body != "drained" {
			t.Fatalf("HTTP response during shutdown = %+v", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("active request did not finish")
	}
	select {
	case err := <-done:
		if err != nil || released.Load() != 1 {
			t.Fatalf("server returned %v, releases %d", err, released.Load())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not finish draining")
	}
}

func TestServerCancelsActiveRequestAtShutdownDeadline(t *testing.T) {
	t.Parallel()
	entered := make(chan struct{})
	cancelled := make(chan time.Time, 1)
	finish, drained := make(chan struct{}), make(chan struct{})
	allowFinish := sync.OnceFunc(func() { close(finish) })
	t.Cleanup(allowFinish)

	holder := &runtime.Holder{}
	t.Cleanup(holder.Close)
	holder.Swap(runtime.NewSnapshot(testContract(t, "sample"), func(r *http.Request, _ contract.RequestMatch, _ []byte, _ generator.Preference) runtime.Response {
		close(entered)
		select {
		case <-r.Context().Done():
			cancelled <- time.Now()
			<-finish
		case <-finish:
		}
		return runtime.Response{Status: http.StatusOK}
	}, func() { close(drained) }))

	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener := &pipelineListener{Listener: raw, readNext: make(chan struct{})}
	t.Cleanup(func() { _ = listener.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		err := runtime.NewServer(holder, nil).Run(ctx, listener, nil)
		holder.Close()
		done <- err
	}()

	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	const request = "GET /sample HTTP/1.1\r\nHost: localhost\r\n\r\n"
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	waitSignal(t, entered, "handler entry")
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	waitSignal(t, listener.readNext, "read of the first pipelined byte")
	started := time.Now()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("server returned %v, want shutdown deadline exceeded", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("server did not return at the shutdown deadline")
	}
	select {
	case at := <-cancelled:
		if elapsed := at.Sub(started); elapsed < 10*time.Second {
			t.Fatalf("handler cancelled after %s, want a 10s grace period", elapsed)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not cancel the active handler")
	}
	select {
	case <-drained:
		t.Fatal("Snapshot released with a cancelled handler still active")
	default:
	}
	allowFinish()
	waitSignal(t, drained, "Snapshot release")
}

type pipelineListener struct {
	net.Listener
	readNext chan struct{}
}

func (l *pipelineListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &pipelineConn{Conn: conn, readNext: sync.OnceFunc(func() { close(l.readNext) })}, nil
}

type pipelineConn struct {
	net.Conn
	readNext func()
}

func (c *pipelineConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	// net/http probes the connection for a pipelined byte while the handler runs.
	if len(p) == 1 && n == 1 {
		c.readNext()
	}
	return n, err
}

func testContract(t *testing.T, id string) *contract.Contract {
	t.Helper()
	c, err := contract.New(contract.SourceBundle{}, []contract.OperationDefinition{
		{ID: id, Method: http.MethodGet, Path: "/sample"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

type trackedListener struct {
	net.Listener
	closed chan struct{}
}

func (l *trackedListener) Close() error {
	err := l.Listener.Close()
	if err == nil {
		close(l.closed)
	}
	return err
}

func waitSignal(t *testing.T, signal <-chan struct{}, description string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", description)
	}
}
