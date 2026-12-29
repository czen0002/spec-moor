//go:build !windows

package inputs

import "os"

func readCapturedFile(path string) ([]byte, error) {
	return os.ReadFile(path)
}
