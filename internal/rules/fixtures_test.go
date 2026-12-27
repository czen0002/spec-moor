package rules

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/czen/specmoor/internal/inputs"
)

func TestRuleActivationPinsMissingFixtureObservation(t *testing.T) {
	for _, rootState := range []string{"existing root", "missing root"} {
		t.Run(rootState, func(t *testing.T) {
			dir := t.TempDir()
			root := filepath.Join(dir, "fixtures")
			if rootState == "existing root" {
				if err := os.Mkdir(root, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			capture := new(inputs.Capture)
			loader := fixtureLoader{directory: dir, capture: capture}
			defer loader.close()
			const name = "pending.json"
			if _, err := loader.pin(name); !errors.Is(err, errFixtureMissing) {
				t.Fatalf("first lookup = %v", err)
			}
			if !capture.Current() {
				t.Fatal("unchanged missing dependency is stale")
			}

			if err := os.MkdirAll(root, 0o700); err != nil {
				t.Fatal(err)
			}
			const content = `"repaired"`
			if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			data, err := loader.pin(name)
			if !errors.Is(err, errFixtureMissing) || data != nil {
				t.Errorf("second lookup = %q, %v; want original absence", data, err)
			}
			if capture.Current() {
				t.Error("repeated lookup masked the repaired dependency")
			}

			fresh := fixtureLoader{directory: dir}
			defer fresh.close()
			data, err = fresh.pin(name)
			if err != nil || string(data) != content {
				t.Fatalf("fresh lookup = %q, %v", data, err)
			}
		})
	}
}
