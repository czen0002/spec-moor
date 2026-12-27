package application

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/czen/specmoor/internal/adapters/libopenapi"
	"github.com/czen/specmoor/internal/contract"
	"github.com/czen/specmoor/internal/inputs"
	"github.com/czen/specmoor/internal/runtime"
)

type registrationProbe struct {
	events chan struct{}
	update func()
}

func (p registrationProbe) Changed() <-chan struct{} { return p.events }
func (p registrationProbe) InputsChanged() bool      { return false }
func (p registrationProbe) Close()                   {}
func (p registrationProbe) Update([]inputs.Path) error {
	p.update()
	return nil
}

func TestReloadRechecksNewInputsAndCoalescesPendingWork(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Error(err)
		}
	}
	const source = `openapi: 3.1.0
info: {title: Reload, version: '1'}
paths:
  /items:
    get:
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema: {$ref: './%s.yaml'}
`
	write("service.yaml", "version: 1\ncontract: contract.yaml\nserver: {port: 0}\n")
	write("contract.yaml", fmt.Sprintf(source, "old"))
	write("old.yaml", "type: string\nenum: [old]\n")
	write("new.yaml", "type: string\nenum: [stale]\n")

	probe := registrationProbe{events: make(chan struct{}, 1)}
	updates := 0
	probe.update = func() {
		updates++
		if updates == 2 {
			// This dependency was captured but had no earlier watch.
			write("new.yaml", "type: string\nenum: [current]\n")
		}
	}
	compileEntered := make(chan int, 8)
	resume := make(chan struct{})
	count := 0
	compile := func(path string, capture *inputs.Capture) (*contract.Contract, libopenapi.CompiledContract, func(), error) {
		count++
		compileEntered <- count
		if count == 2 || count == 4 {
			select {
			case <-resume:
			case <-t.Context().Done():
			}
		}
		return (libopenapi.Loader{}).CompileInputs(path, capture)
	}
	ctx, cancel := context.WithCancel(t.Context())
	events := make(chan Event, 8)
	done := make(chan error, 1)
	go func() {
		done <- start(ctx, StartOptions{ConfigDir: dir}, func(event Event) {
			events <- event
		}, compile, func() (reloadWatcher, error) { return probe, nil })
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("Start did not shut down")
		}
	})
	next := func(kind string) Event {
		t.Helper()
		select {
		case event := <-events:
			if event.Type != kind {
				t.Fatalf("received event %+v, want %s", event, kind)
			}
			return event
		case <-time.After(4 * time.Second):
			t.Fatalf("timed out waiting for %s", kind)
			return Event{}
		}
	}
	waitForCompile := func(want int) {
		t.Helper()
		select {
		case got := <-compileEntered:
			if got != want {
				t.Fatalf("compile count = %d, want %d", got, want)
			}
		case <-time.After(4 * time.Second):
			t.Fatalf("timed out waiting for compile %d", want)
		}
	}

	address := next("listener-ready").Address
	waitForCompile(1)
	write("contract.yaml", fmt.Sprintf(source, "new"))
	probe.events <- struct{}{}
	waitForCompile(2)
	for range 50 {
		select {
		case probe.events <- struct{}{}:
		default:
		}
	}
	resume <- struct{}{}
	waitForCompile(3)
	next("reload-accepted")
	req, err := http.NewRequestWithContext(t.Context(), "GET", "http://"+address+"/items", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := (&http.Client{Timeout: time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusOK || string(body) != `"current"` {
		t.Fatalf("registered input = HTTP %d %s, err = %v", response.StatusCode, body, err)
	}
	select {
	case got := <-compileEntered:
		t.Fatalf("pending events produced an extra compile %d", got)
	case <-time.After(3 * reloadDebounce):
	}

	probe.events <- struct{}{}
	waitForCompile(4)
	cancel()
	select {
	case err := <-done:
		done <- err
		t.Fatalf("Start returned before reload finished: %v", err)
	case <-time.After(reloadDebounce):
	}
	resume <- struct{}{}
}

func TestRuleActivationHeldLease(t *testing.T) {
	root := copyContractOwnershipExample(t, flightServiceExample)
	options := StartOptions{StartDir: root}
	cfg, err := resolveInput(Input{StartDir: root})
	if err != nil {
		t.Fatal(err)
	}
	var compiles, releases int
	compile := countContractCompiles(&compiles, &releases)
	watcher := registrationProbe{update: func() {}}
	prepared, err := prepareStartupService(t.Context(), options, compile, options.generationOverrides(), watcher)
	if err != nil {
		t.Fatal(err)
	}
	holder := &runtime.Holder{}
	holder.Swap(serviceSnapshot(prepared.service, "", nil))
	t.Cleanup(holder.Close)
	old, release, ok := holder.Acquire()
	if !ok {
		t.Fatal("initial Snapshot unavailable")
	}
	t.Cleanup(release)
	rulePath := filepath.Join(cfg.Directory, "rules", "bookings.yaml")
	source, err := os.ReadFile(rulePath)
	if err != nil {
		t.Fatal(err)
	}
	writeContractOwnershipFile(t, rulePath, strings.Replace(string(source), "enabled: true", "enabled: false", 1))
	var event Event
	coordinator := reloadCoordinator{
		startup: cfg, generation: options.generationOverrides(), compile: compile, watcher: watcher,
		holder: holder, activePaths: prepared.capture.Paths(), report: func(e Event) { event = e },
	}
	if retry := coordinator.reload(t.Context()); retry || event.Type != "reload-accepted" || compiles != 2 || releases != 0 {
		t.Fatalf("reload: %+v, %d compiles, %d releases", event, compiles, releases)
	}
	current, releaseNew, ok := holder.Acquire()
	if !ok {
		t.Fatal("replacement Snapshot unavailable")
	}
	defer releaseNew()
	if current == old {
		t.Fatal("toggle retained previous Snapshot")
	}
	release()
	if releases != 1 {
		t.Fatalf("released %d Contracts after last old reader", releases)
	}
}
