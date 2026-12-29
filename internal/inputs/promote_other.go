//go:build !darwin && !linux && !windows

package inputs

import (
	"errors"
	"os"
)

func renameExclusive(*os.File, *stagedFile) error {
	return errors.New("exclusive file publication is unsupported")
}
