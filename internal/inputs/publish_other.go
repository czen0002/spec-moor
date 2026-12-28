//go:build !unix

package inputs

import "os"

const stageReadFlags = os.O_RDONLY

const directoryOpenSuffix = ""
