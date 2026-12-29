package inputs_test

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/czen/specmoor/internal/inputs"
	"golang.org/x/sys/windows"
)

// Windows exposes the new name before the rename handle closes. Hold the
// same access rights open to test that interval without depending on timing.
func TestPublishCreateOnlyReadDuringRename(t *testing.T) {
	dir, pair := serviceFiles(t)
	if err := inputs.Publish(dir, pair); err != nil {
		t.Fatal(err)
	}
	for _, f := range pair {
		t.Run(f.Directory, func(t *testing.T) {
			path := filepath.Join(dir, f.Directory, f.Name)
			name, err := windows.UTF16PtrFromString(path)
			if err != nil {
				t.Fatal(err)
			}
			handle, err := windows.CreateFile(name, windows.DELETE|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE,
				windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
				windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(handle)

			if f.Directory == "fixtures" {
				root, err := inputs.OpenFixtureRoot(filepath.Dir(path))
				if err != nil {
					t.Fatal(err)
				}
				defer root.Close()
				got, err := root.ReadFile(f.Name)
				if err != nil || !bytes.Equal(got, f.Data) {
					t.Fatalf("read Fixture during rename: got %d bytes, %v", len(got), err)
				}
				return
			}
			var capture inputs.Capture
			got, err := capture.ReadFile(path)
			if err != nil || !bytes.Equal(got, f.Data) {
				t.Fatalf("read during rename: got %d bytes, %v", len(got), err)
			}
			if !capture.Current() {
				t.Fatal("unchanged input could not be rechecked during rename")
			}
		})
	}
}
