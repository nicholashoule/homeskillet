//go:build linux || darwin

// Discarding what was typed before a question, on Linux and macOS.

package setup

import "os"

// discardTyped discards what was typed on file, when it is a terminal, and
// has not been read. Anything else, such as a pipe or /dev/null, refuses the
// request and keeps what it holds, so answers a script sends all count. A
// terminal that refuses it, as one that has hung up, has nothing to discard,
// and reading the answer from it then fails. So no failure matters here.
func discardTyped(file *os.File) error {
	connection, err := file.SyscallConn()
	if err != nil {
		return err
	}
	return connection.Control(flushInput)
}
