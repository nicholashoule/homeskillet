//go:build linux || darwin || windows

// The check command, which reads a repository as the other commands do and
// lists every issue they would refuse it for, or says that it is valid.

package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nicholashoule/homeskillet/internal/config"
	"github.com/nicholashoule/homeskillet/internal/link"
	"github.com/nicholashoule/homeskillet/internal/setup"
	"github.com/nicholashoule/homeskillet/internal/trust"
)

// runCheck checks the repository for check and reports each issue, or that
// it is valid, exiting with an error when there are issues. It changes
// nothing and never looks at the home directory, so it suits a repository
// being edited and continuous integration alike; status says what linking
// would change in a home.
func runCheck(inv invocation, output io.Writer) error {
	repo, err := canonicalDirectory(inv.repo)
	if err != nil {
		return noRepository(err)
	}
	if err := trust.CheckLocation(repo); err != nil {
		return fmt.Errorf("repository: %w", err)
	}
	manifest, issues := checkRepository(repo)
	v := newView(output)
	if v == nil {
		return checkLines(repo, issues, checkNotes(repo, manifest), output)
	}
	return v.check(output, repo, manifest, issues)
}

// check writes check's result for a person: the repository and its
// manifests, then each issue and a closing line, or else what the valid
// repository holds. It returns a reported error when there are issues.
func (v *view) check(output io.Writer, repo string, manifest config.Manifest, issues []error) error {
	// A directory that is no configuration repository at all has no issues
	// to list, only that: what one holds, and how to name one or start one.
	if len(issues) == 1 && errors.Is(issues[0], config.ErrNothingToManage) {
		text := fmt.Sprintf("%s\n  directory: %s\n\n%s %s holds no %s/ directory, %s, or %s.\n"+
			"Name a repository, as in homeskillet check ~/dotfiles, or start one with homeskillet init ~/dotfiles.\n",
			paint(v.color, styleHeading, "homeskillet check"), v.path(repo),
			paint(v.color, styleAttention, "Not a configuration repository:"), v.path(repo), config.HomeDir, config.FileName, config.DotfilesFileName)
		if _, err := io.WriteString(output, text); err != nil {
			return err
		}
		return reportedError{invalid(repo, issues)}
	}
	var found []string
	for _, name := range config.FileNames() {
		if _, err := os.Lstat(filepath.Join(repo, name)); err == nil {
			found = append(found, name)
		}
	}
	manifests := strings.Join(found, ", ")
	if manifests == "" {
		manifests = "none; files are found under " + config.HomeDir + "/"
	}
	text := fmt.Sprintf("%s\n  %-11s %s\n  %-11s %s\n\n", paint(v.color, styleHeading, "homeskillet check"), "repository:", v.path(repo), "manifests:", manifests)
	if len(issues) == 0 {
		platforms := "every platform"
		if len(manifest.Platforms) > 0 {
			platforms = strings.Join(manifest.Platforms, ", ")
		}
		var parts []string
		if n := len(manifest.Files); n > 0 {
			parts = append(parts, files(n, "file"))
		}
		if n := len(manifest.Setup); n > 0 {
			parts = append(parts, files(n, "setup step"))
		}
		contents := list(parts...)
		if contents == "" {
			contents = "nothing to link or set up yet"
		}
		if _, err := io.WriteString(output, text); err != nil {
			return err
		}
		if notes := checkNotes(repo, manifest); len(notes) > 0 {
			g := group{heading: fmt.Sprintf("Notes (%d)", len(notes))}
			for _, note := range notes {
				g.entries = append(g.entries, [2]string{note, ""})
			}
			if err := v.writeGroup(output, g); err != nil {
				return err
			}
		}
		_, err := fmt.Fprintf(output, "%s %s, for %s.\n", paint(v.color, styleGood, "Valid:"), contents, platforms)
		return err
	}
	if _, err := io.WriteString(output, text); err != nil {
		return err
	}
	g := group{heading: fmt.Sprintf("Issues (%d)", len(issues)), style: styleAttention}
	for _, issue := range issues {
		g.entries = append(g.entries, [2]string{oneLine(issue), ""})
	}
	if err := v.writeGroup(output, g); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(output, paint(v.color, styleAttention, "Not valid:")+" link, status, and setup refuse this repository until these are fixed."); err != nil {
		return err
	}
	return reportedError{invalid(repo, issues)}
}

// checkRepository returns the repository's merged manifest and every issue
// that would make the other commands refuse it, for every platform rather
// than only this one: where it is and who may change it (see
// trust.CheckRepository), its manifests (see config.Load), each file they
// list or home/ holds (see link.CheckSource), and each setup step's inputs
// (see setup.CheckInput).
func checkRepository(repo string) (config.Manifest, []error) {
	var issues []error
	owned := trust.CheckRepository(repo)
	if owned != nil {
		issues = append(issues, owned)
	}
	manifest, err := config.Load(repo)
	issues = append(issues, config.Issues(err)...)
	// A repository others can change would fail the same check again for
	// every file in it, so its files are checked one by one only once it
	// passes.
	if err != nil || owned != nil {
		return manifest, issues
	}
	// Entries for different platforms may share a source; it is one issue.
	checked := make(map[string]bool)
	for _, entry := range manifest.Files {
		source := filepath.Join(repo, entry.Source)
		if checked[source] {
			continue
		}
		checked[source] = true
		if err := link.CheckSource(repo, source); errors.Is(err, fs.ErrNotExist) {
			issues = append(issues, fmt.Errorf("%s is listed, but the repository has no such file", displayPath(entry.Source)))
		} else if err != nil {
			issues = append(issues, err)
		}
	}
	// A step's input that cannot be read would stop setup before any step runs.
	for i := range manifest.Setup {
		step := &manifest.Setup[i]
		for _, input := range step.Inputs {
			if err := setup.CheckInput(repo, input); errors.Is(err, fs.ErrNotExist) {
				issues = append(issues, fmt.Errorf("setup step %s: input %s is listed, but the repository has no such file", step.Name, input))
			} else if err != nil {
				issues = append(issues, fmt.Errorf("setup step %s: %w", step.Name, err))
			}
		}
	}
	return manifest, issues
}

// forShell holds the characters that make a word one for a shell to read
// rather than the name of a file.
const forShell = " \t\r\n\"'`$&|;<>()*?[]{}\\"

// absentWords returns the words in step's commands that plainly name a file in
// the repository, as steps run from its root, yet name nothing there: those
// that start with home/, once each. A program named without its extension is
// left to setup, since Windows finds it with one, and so is a word only a
// shell can read, such as a whole command after -c or a pattern.
func absentWords(repo string, step *config.Step) []string {
	var absent []string
	for _, command := range step.Run {
		for i, word := range command {
			name := path.Clean(word)
			if !strings.HasPrefix(name, config.HomeDir+"/") || strings.ContainsAny(word, forShell) ||
				i == 0 && path.Ext(name) == "" || slices.Contains(absent, name) {
				continue
			}
			if _, err := os.Lstat(filepath.Join(repo, filepath.FromSlash(name))); errors.Is(err, fs.ErrNotExist) {
				absent = append(absent, name)
			}
		}
	}
	return absent
}

// checkNotes returns what is worth knowing of a valid repository though it may
// be as meant. A step that names a file under home/ the repository lacks fails
// only once it runs, often on a new machine, unless it or an earlier one makes
// the file, as git clone does, which only running them would tell. A step that
// is never done is so on purpose, or by a creates forgotten.
func checkNotes(repo string, manifest config.Manifest) []string {
	var notes []string
	for i := range manifest.Setup {
		step := &manifest.Setup[i]
		for _, name := range absentWords(repo, step) {
			notes = append(notes, "setup step "+step.Name+" names "+name+", which the repository does not have; fix the name, unless a step makes it")
		}
		if step.Creates == "" && step.Provides == "" && step.Inputs == nil {
			notes = append(notes, "setup step "+step.Name+" is offered on every run, as it has no creates, provides, or inputs")
		}
	}
	return notes
}

// checkLines writes check's result for scripts: a line per issue, "issue"
// and the issue, or else "valid" and the repository, then a line per note.
func checkLines(repo string, issues []error, notes []string, output io.Writer) error {
	var text strings.Builder
	if len(issues) == 0 {
		text.WriteString("valid\t" + repo + "\n")
		for _, note := range notes {
			text.WriteString("note\t" + note + "\n")
		}
		_, err := io.WriteString(output, text.String())
		return err
	}
	for _, issue := range issues {
		text.WriteString("issue\t" + oneLine(issue) + "\n")
	}
	if _, err := io.WriteString(output, text.String()); err != nil {
		return err
	}
	return invalid(repo, issues)
}

// invalid is the error check exits with when the repository has issues.
func invalid(repo string, issues []error) error {
	return fmt.Errorf("%s is not valid: %s", displayPath(repo), files(len(issues), "issue"))
}

// oneLine returns err's text on one line, with any lines of advice after the
// first joined to it, so each issue stays one entry in the view and one line
// for scripts.
func oneLine(err error) string {
	lines := strings.Split(err.Error(), "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	return strings.Join(lines, " ")
}
