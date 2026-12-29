package inputs_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/czen/specmoor/internal/inputs"
)

func serviceFiles(t *testing.T) (string, []inputs.NewFile) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"fixtures", "rules"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return dir, []inputs.NewFile{
		{Directory: "fixtures", Name: "ok.json", Data: []byte("null")},
		{Directory: "rules", Name: "ok.yaml", Data: []byte("version: 1\nrules:\n  - id: ok\n    enabled: false\n    operationId: getBooking\n    response: {status: 200, fixture: ok.json}\n")},
	}
}

func checkFiles(t *testing.T, dir string, want ...inputs.NewFile) {
	t.Helper()
	for _, folder := range []string{"fixtures", "rules"} {
		var names []string
		for _, f := range want {
			if f.Directory == folder {
				names = append(names, f.Name)
				got, err := os.ReadFile(filepath.Join(dir, folder, f.Name))
				if err != nil || !bytes.Equal(got, f.Data) {
					t.Fatalf("unexpected contents of %s (%d bytes, %v)", f.Name, len(got), err)
				}
			}
		}
		entries, err := os.ReadDir(filepath.Join(dir, folder))
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, entry := range entries {
			got = append(got, entry.Name())
		}
		if !slices.Equal(got, names) {
			t.Fatalf("%s entries %q, want %q", folder, got, names)
		}
	}
}

func TestPublishCreateOnly(t *testing.T) {
	dir, pair := serviceFiles(t)
	rulePath := filepath.Join(dir, "rules", "ok.yaml")
	if err := os.WriteFile(rulePath, []byte("sentinel"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := inputs.Publish(dir, pair); err == nil {
		t.Fatal("overwrote existing Rule")
	}
	if got, err := os.ReadFile(rulePath); err != nil || string(got) != "sentinel" {
		t.Fatal(err, string(got))
	}
	checkFiles(t, dir, inputs.NewFile{Directory: "rules", Name: "ok.yaml", Data: []byte("sentinel")})
}

func TestPublishCreateOnlySingle(t *testing.T) {
	for i, name := range []string{"Fixture", "Rule"} {
		t.Run(name, func(t *testing.T) {
			dir, pair := serviceFiles(t)
			single := []inputs.NewFile{pair[i]}
			if err := inputs.Publish(dir, single); err != nil {
				t.Fatal(err)
			}
			pair[i].Data = []byte("another writer")
			if err := inputs.Publish(dir, pair); err == nil {
				t.Fatal("accepted an existing destination")
			}
			checkFiles(t, dir, single...)
		})
	}
}

func TestPublishCreateOnlyVisibleBytes(t *testing.T) {
	dir, pair := serviceFiles(t)
	fixtures, err := inputs.OpenFixtureRoot(filepath.Join(dir, "fixtures"))
	if err != nil {
		t.Fatal(err)
	}
	defer fixtures.Close()
	// Observe the two names through the same readers as a Service reload.
	// Ordinary os.ReadFile on Windows denies a still-open rename handle.
	var capture inputs.Capture
	read := func(f inputs.NewFile) ([]byte, error) {
		if f.Directory == "fixtures" {
			return fixtures.ReadFile(f.Name)
		}
		return capture.ReadFile(filepath.Join(dir, f.Directory, f.Name))
	}
	pair[0].Data = bytes.Repeat([]byte{0, 1, 0xff}, 1<<19)
	pair[1].Data = append(pair[1].Data, bytes.Repeat([]byte("# comment\n"), 1<<17)...)
	done := make(chan error, 1)
	go func() { done <- inputs.Publish(dir, pair) }()
	for {
		// Look for the Rule first. Once visible its Fixture must be readable.
		var visible bool
		for i := 1; i >= 0; i-- {
			f := pair[i]
			got, err := read(f)
			if errors.Is(err, os.ErrNotExist) && !visible {
				continue
			}
			visible = true
			if err != nil {
				t.Fatalf("read visible %s: %v", f.Name, err)
			}
			if !bytes.Equal(got, f.Data) {
				t.Fatalf("incomplete %s (%d bytes)", f.Name, len(got))
			}
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			checkFiles(t, dir, pair...)
			return
		default:
		}
	}
}

func TestPublishCreateOnlyConcurrent(t *testing.T) {
	dir, pair := serviceFiles(t)
	first, second := pair[1], pair[1]
	second.Data = []byte("version: 1\nrules: []\n")
	start := make(chan struct{})
	type result struct {
		file inputs.NewFile
		err  error
	}
	results := make(chan result, 2)
	for _, f := range []inputs.NewFile{first, second} {
		go func() {
			<-start
			results <- result{f, inputs.Publish(dir, []inputs.NewFile{f})}
		}()
	}
	close(start)
	a, b := <-results, <-results
	if (a.err == nil) == (b.err == nil) {
		t.Fatalf("expected one winner, got %v and %v", a.err, b.err)
	}
	if a.err != nil {
		a, b = b, a
	}
	want := []inputs.NewFile{a.file}
	// If both writers staged before one won, the loser must report its
	// complete residual. Nothing else may survive the race.
	entries, err := os.ReadDir(filepath.Join(dir, "rules"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "darwin" {
		stages, err := os.ReadDir(filepath.Join(dir, ".local"))
		if err != nil || len(stages) < 1 || len(stages) > 2 {
			t.Fatalf("unexpected staging copies: %v, %v", stages, err)
		}
		winners := 0
		for _, stage := range stages {
			path := ".local/" + stage.Name()
			got, err := os.ReadFile(filepath.Join(dir, path))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Equal(got, a.file.Data) {
				winners++
			} else if !bytes.Equal(got, b.file.Data) || !strings.Contains(b.err.Error(), path) {
				t.Fatalf("unreported or incomplete losing stage %q: %v", path, b.err)
			}
		}
		if winners != 1 {
			t.Fatalf("expected one private copy of the winning Rule, got %d", winners)
		}
	}
	if runtime.GOOS == "windows" && len(entries) == 2 {
		stage := entries[0].Name()
		if !strings.HasPrefix(stage, ".#specmoor-") || !strings.HasSuffix(stage, ".tmp") || !strings.Contains(b.err.Error(), "rules/"+stage) {
			t.Fatalf("unexpected race residue: %v, %v", entries, b.err)
		}
		b.file.Name = stage
		want = []inputs.NewFile{b.file, a.file}
	}
	checkFiles(t, dir, want...)
}

func TestPublishCreateOnlyInvalid(t *testing.T) {
	dir, pair := serviceFiles(t)
	cases := [][]inputs.NewFile{nil, {pair[1], pair[0]}, {pair[0], pair[0]}, {pair[0], pair[1], pair[1]},
		{{Directory: ".", Name: "bad"}}, {{Directory: "rules/../fixtures", Name: "bad"}}}
	for _, name := range []string{"", ".", "..", " ", "alias.", "alias ", "../bad", "sub/file", "sub\\file", "C:bad", "x\x00y", "x\ny", filepath.Join(dir, "bad")} {
		cases = append(cases, []inputs.NewFile{{Directory: "rules", Name: name}})
	}
	for _, files := range cases {
		if err := inputs.Publish(dir, files); err == nil {
			t.Fatalf("accepted %+v", files)
		}
	}
	checkFiles(t, dir)
}

func TestPublishCreateOnlyUnsafePaths(t *testing.T) {
	for _, name := range []string{"Service link", "Service link with trailing slash", "directory link", "file link", "regular parent", "directory target"} {
		t.Run(name, func(t *testing.T) {
			dir, pair := serviceFiles(t)
			outside := t.TempDir()
			rules := filepath.Join(dir, "rules")
			target := filepath.Join(rules, "ok.yaml")
			var err error
			switch name {
			case "Service link", "Service link with trailing slash":
				link := filepath.Join(t.TempDir(), "alias")
				err = os.Symlink(dir, link)
				dir = link
				if name == "Service link with trailing slash" {
					dir += "/"
				}
			case "directory link", "regular parent":
				if err := os.Remove(rules); err != nil {
					t.Fatal(err)
				}
				if name == "directory link" {
					err = os.Symlink(outside, rules)
				} else {
					err = os.WriteFile(rules, nil, 0o600)
				}
			case "file link":
				err = os.Symlink(filepath.Join(outside, "missing"), target)
			case "directory target":
				err = os.Mkdir(target, 0o700)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := inputs.Publish(dir, pair); err == nil {
				t.Fatal("accepted unsafe path")
			}
			for _, path := range []string{outside, filepath.Join(dir, "fixtures")} {
				if entries, err := os.ReadDir(path); err != nil || len(entries) != 0 {
					t.Fatalf("unexpected write to %s: %v, %v", path, entries, err)
				}
			}
		})
	}
}
