//go:build unix

package persistence

import "syscall"

// A replacement symlink must not be followed, and a FIFO must not block startup.
const historyReadFlags = syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
