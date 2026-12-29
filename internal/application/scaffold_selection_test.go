package application

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/czen/specmoor/internal/inputs"
)

func TestScaffoldServiceReplacement(t *testing.T) {
	for _, selector := range []string{"explicit", "discovered"} {
		for _, when := range []string{"before load", "after load", "restored after load"} {
			for _, kind := range []string{"Rule", "pair", "Fixture"} {
				t.Run(selector+"/"+when+"/"+kind, func(t *testing.T) {
					root := copyContractOwnershipExample(t, flightServiceExample)
					selected := filepath.Join(root, ".specmoor")
					replacement := filepath.Join(copyContractOwnershipExample(t, flightServiceExample), ".specmoor")
					// Keep getStatus in both Contracts so a lookup failure cannot
					// hide the substitution. Use a different response in B.
					api, err := os.ReadFile(filepath.Join(root, "openapi", "api.yaml"))
					if err != nil {
						t.Fatal(err)
					}
					writeContractOwnershipFile(t, filepath.Join(replacement, "other.yaml"), strings.NewReplacer("example: example", "example: ready", "./schemas.json", "../openapi/schemas.json").Replace(string(api)))
					writeContractOwnershipFile(t, filepath.Join(replacement, "service.yaml"), "version: 1\ncontract: other.yaml\n")
					original := filepath.Join(root, "original")
					a, b := contractOwnershipTree(t, selected), contractOwnershipTree(t, replacement)
					swap := func() {
						if err := os.Rename(selected, original); err != nil {
							if runtime.GOOS == "windows" && (errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.Errno(32))) {
								t.Skip("Windows prevented moving the open Service")
							}
							t.Fatal(err)
						}
						if err := os.Rename(replacement, selected); err != nil {
							t.Fatal(err)
						}
					}
					load := func(dir *inputs.ServiceDirectory, capture *inputs.Capture) (*compiledContract, error) {
						if when != "after load" {
							swap()
						}
						c, err := openSelectedContract(dir, capture)
						if when == "after load" {
							swap()
						}
						if when == "restored after load" {
							if err := os.Rename(selected, replacement); err != nil {
								t.Fatal(err)
							}
							if err := os.Rename(original, selected); err != nil {
								t.Fatal(err)
							}
							original, selected = selected, replacement
						}
						return c, err
					}
					in := Input{StartDir: filepath.Join(root, "openapi")}
					if selector == "explicit" {
						in.ConfigDir = selected
					}
					created, err := createFiles(in, GenerationOptions{Anchor: "getStatus"}, kind != "Fixture", kind != "Rule", load)
					if err == nil || !strings.Contains(err.Error(), "Service directory") || len(created.Paths) != 0 {
						t.Errorf("unexpected result: %+v, %v", created, err)
					}
					if !maps.Equal(a, contractOwnershipTree(t, original)) || !maps.Equal(b, contractOwnershipTree(t, selected)) {
						t.Fatal("changed original or replacement Service")
					}
				})
			}
		}
	}
}
