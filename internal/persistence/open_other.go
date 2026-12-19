//go:build !unix

package persistence

import "os"

const historyReadFlags = os.O_RDONLY
