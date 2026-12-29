//go:build !darwin

package inputs

import "os"

// Linux and Windows stage directly in each destination directory.
func openStageDirectory(*os.Root, []stagedFile) (*os.Root, error) { return nil, nil }
