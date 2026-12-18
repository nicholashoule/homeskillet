//go:build linux || darwin || windows

// A test that only what is typed after a question answers it, on a real
// terminal: a pseudoterminal on Linux and macOS, a console of its own on
// Windows (see testTerminal).

package setup

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"
)

// answerAfter is an output that types answer once a question is written to it,
// as a person who reads the question first does.
type answerAfter struct {
	bytes.Buffer
	answer string
	typed  func(string)
}

func (w *answerAfter) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	if strings.Contains(string(p), "[y/N]") {
		w.typed(w.answer)
	}
	return n, err
}

// TestConfirmIgnoresWhatWasTypedBefore checks that a yes typed before the
// question, as while an earlier step still runs, approves nothing, nor keeps
// the answer given after it from counting.
func TestConfirmIgnoresWhatWasTypedBefore(t *testing.T) {
	onTerminal(t, func(t *testing.T, terminal *os.File, typed func(string)) {
		for answer, want := range map[string]bool{"n\n": false, "y\n": true} {
			for _, early := range []string{"y\n", "n\ny\n", "y"} {
				typed(early)
				type result struct {
					approved bool
					err      error
				}
				done := make(chan result, 1)
				go func() {
					approved, err := Confirm(terminal, &answerAfter{answer: answer, typed: typed}, "Run this step?")
					done <- result{approved, err}
				}()
				select {
				case got := <-done:
					if got.err != nil || got.approved != want {
						t.Errorf("%q before the question, %q after: approved %v, %v", early, answer, got.approved, got.err)
					}
				case <-time.After(10 * time.Second):
					t.Fatalf("%q before the question, %q after: no answer read", early, answer)
				}
			}
		}
	})
}
