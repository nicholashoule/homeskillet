// The request that discards a terminal's unread input on Linux (see
// discardTyped).

package setup

import (
	"runtime"
	"syscall"
)

// flushInput asks the kernel to discard the unread input of the terminal fd,
// as tcflush does in C.
func flushInput(fd uintptr) {
	// Package syscall leaves TCFLSH out on some architectures, and these
	// number it differently from the rest.
	request := uintptr(0x540B)
	switch runtime.GOARCH {
	case "mips", "mipsle", "mips64", "mips64le":
		request = 0x5407
	case "ppc64", "ppc64le":
		request = 0x2000741F
	}
	_, _, _ = syscall.Syscall(syscall.SYS_IOCTL, fd, request, syscall.TCIFLUSH)
}
