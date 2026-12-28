//go:build unix

package inputs

import "syscall"

// A FIFO substituted after Lstat must not make publication wait for a writer.
const stageReadFlags = syscall.O_RDONLY | syscall.O_NONBLOCK | syscall.O_NOFOLLOW

// Force directory traversal at open time, before a substituted FIFO can block.
const directoryOpenSuffix = "/."
