// The wsl command on Windows: installing homeskillet's Linux build in a WSL
// distribution, and running status, link, unlink, and setup there, on a copy
// of a Windows clone or on a clone already in the distribution.

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nicholashoule/homeskillet/internal/config"
	"github.com/nicholashoule/homeskillet/internal/install"
	"github.com/nicholashoule/homeskillet/internal/mirror"
	"github.com/nicholashoule/homeskillet/internal/safefile"
	"github.com/nicholashoule/homeskillet/internal/trust"
	"github.com/nicholashoule/homeskillet/internal/version"
	"github.com/nicholashoule/homeskillet/internal/wsl"
)

// hasDistribution reports whether WSL has a distribution, without starting
// it. It is a variable so that tests do not depend on the machine's.
var hasDistribution = func() bool {
	_, err := wsl.Open("")
	return err == nil
}

// errStopped stops a copy being sent once the distribution has stopped
// reading it.
var errStopped = errors.New("the distribution stopped reading the copy")

// runWSL runs wsl: install, or one of the other commands in the
// distribution with homeskillet's Linux build, which must be this version so
// that the two read a copy alike. A repository written / or ~ first is
// already in the distribution; any other is a Windows clone, copied there
// first (see copyRepository).
func runWSL(ctx context.Context, inv invocation, input io.Reader, output, diagnostics io.Writer) error {
	runner, err := wsl.Open(inv.wsl.distribution)
	if err != nil {
		return err
	}
	if err := runner.Start(ctx); err != nil {
		return err
	}
	if inv.sub == "install" {
		return installWSL(ctx, runner, inv, output, diagnostics)
	}
	command, err := findLinuxBuild(ctx, runner, inv.home)
	if err != nil {
		return err
	}
	args := []string{inv.sub, inDistribution(inv.repo)}
	if !linuxPath(inv.repo) {
		onCopy, cleanup, err := copyRepository(ctx, runner, command, inv, diagnostics)
		if err != nil {
			return err
		}
		defer cleanup()
		moved, err := afterMove(ctx, runner, command, inv)
		if err != nil {
			return err
		}
		args = slices.Concat(moved, onCopy)
	}
	args = append(append([]string{command}, args...), inv.wsl.forward...)
	return ranInWSL(runner.Run(ctx, input, output, diagnostics, args...))
}

// ranInWSL returns the error wsl exits with after running a command in the
// distribution. A command that ran and failed has said why, as wsl.exe has
// when it could not run it, so only the exit status is left to report.
func ranInWSL(err error) error {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return sameStatus(exit)
	}
	return err
}

// findLinuxBuild returns the homeskillet command in the distribution that is
// this version, so that the two read a copy alike: the one in home's
// .local/bin, where wsl install --home puts it, when a home is given, or else
// the one in the distribution user's own home, where wsl install puts it. A
// home given is where to link, so a build installed only in the user's own
// home serves it too. A build of another version is passed over, and named
// when no build matches.
func findLinuxBuild(ctx context.Context, runner wsl.Runner, home string) (string, error) {
	candidates := []string{linuxCommand("")}
	if own := linuxCommand(home); home != "" && own != candidates[0] {
		candidates = append([]string{own}, candidates...)
	}
	want := version.Current().Version
	var others, places []string
	for _, command := range candidates {
		place := shownCommand(command)
		places = append(places, place)
		output, err := runner.Output(ctx, nil, command, "version")
		if err != nil {
			continue
		}
		if have := versionOf(output); have != want {
			others = append(others, fmt.Sprintf("%s at %s", have, place))
			continue
		}
		return command, nil
	}
	if len(others) > 0 {
		return "", fmt.Errorf("%s has homeskillet %s, and this is %s; run homeskillet wsl install so the two match",
			runner.Distribution(), strings.Join(others, " and "), want)
	}
	return "", fmt.Errorf("homeskillet is not installed in %s, at %s\n  install it there with: homeskillet wsl install",
		runner.Distribution(), strings.Join(places, " or "))
}

// shownCommand returns command, relative to the user's home in the
// distribution, as a person reads it: .local/bin/homeskillet as
// ~/.local/bin/homeskillet.
func shownCommand(command string) string {
	if path.IsAbs(command) {
		return command
	}
	return "~/" + command
}

// copyRepository copies the Windows clone inv names into the distribution,
// after the checks every other command makes of a repository, and returns the
// words that run inv's command on the copy there, and what removes the copy
// afterward if it is temporary.
//
// link, unlink, and setup bring the copy in the data directory up to date
// first. status and dry runs change nothing. status reports on that copy as it
// is, since links lead into it, saying so when it differs from the clone. A
// dry run must show what the command itself would do, after its update, so
// when the two differ it reads a temporary copy of the clone in that copy's
// place (see previewCommand). With no copy yet, both use a temporary one.
func copyRepository(ctx context.Context, runner wsl.Runner, command string, inv invocation, diagnostics io.Writer) ([]string, func(), error) {
	none := func() {}
	repo, err := windowsRepository(inv, runner.Distribution())
	if err != nil {
		return nil, none, err
	}
	if err := trust.CheckRepository(repo); err != nil {
		return nil, none, err
	}
	if _, err := config.Load(repo); err != nil {
		return nil, none, err
	}
	send := func(mode string, operands ...string) (string, error) {
		args := append(append([]string{command, mirrorCommand, mode, mirrorName(repo)}, operands...), mirrorOptions(inv)...)
		return sendCopy(ctx, runner, repo, args)
	}
	if inv.sub != "status" && !inv.dryRun {
		updated, err := send("update", repo)
		if err != nil {
			return nil, none, err
		}
		copied, err := reportUpdate(updated, repo, runner.Distribution(), diagnostics, inv.quiet)
		return []string{inv.sub, copied}, none, err
	}
	compared, err := send("compare")
	if err != nil {
		return nil, none, err
	}
	var preview []string
	if compared != "none" {
		previewing := inv.sub != "status"
		copied, differs, err := existingCopy(compared, repo, runner.Distribution(), previewing, diagnostics)
		if err != nil || !differs || !previewing {
			return []string{inv.sub, copied}, none, err
		}
		preview = []string{previewCommand, copied}
	}
	copied, err := send("temporary")
	if err != nil {
		return nil, none, err
	}
	// Only the directory runMirror made, never a path that merely came back.
	dir := path.Dir(copied)
	if !path.IsAbs(dir) || !strings.HasPrefix(path.Base(dir), "homeskillet-mirror-") {
		return nil, none, fmt.Errorf("the temporary copy is at %q, not where it should be", copied)
	}
	return append(preview, inv.sub, copied), func() { _, _ = runner.Output(context.WithoutCancel(ctx), nil, "rm", "-rf", "--", dir) }, nil
}

// afterMove returns the words to put before inv's command in the distribution
// when Windows clones whose copies are linked there are gone, as after one
// moved (see movedCommand): none when every clone is there, or for setup,
// which looks at no link.
func afterMove(ctx context.Context, runner wsl.Runner, command string, inv invocation) ([]string, error) {
	if inv.sub == "setup" {
		return nil, nil
	}
	sources, err := runner.Output(ctx, nil, append([]string{command, mirrorCommand, "sources"}, mirrorOptions(inv)...)...)
	if err != nil {
		return nil, err
	}
	gone := goneClones(sources)
	if len(gone) == 0 {
		return nil, nil
	}
	return []string{movedCommand, strings.Join(gone, ",")}, nil
}

// goneClones reads what mirrorCommand's sources wrote, and returns the names of
// the copies whose Windows clones are no longer there. One that cannot be
// looked at counts as there, and so does one on a drive that is not there now,
// unlike a repository linked here: the links in the distribution lead to the
// copy, so they still work, and are not for another repository to take. Windows
// reports a server that does not answer as a path that does not exist, so the
// drive is looked at first. Only a path on a drive is looked at: to look at one
// on a network share would sign in to whatever server it names.
func goneClones(sources string) []string {
	var gone []string
	for line := range strings.Lines(sources) {
		name, clone, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		drive := filepath.VolumeName(clone)
		if !mirror.ValidName(name) || !filepath.IsAbs(clone) || len(drive) != len("C:") {
			continue
		}
		if _, err := os.Stat(drive + `\`); err != nil {
			continue
		}
		if _, err := os.Lstat(clone); errors.Is(err, fs.ErrNotExist) {
			gone = append(gone, name)
		}
	}
	return gone
}

// windowsRepository returns the Windows clone wsl copies, canonical and in a
// place homeskillet acts on: the one named, or with none named the current
// directory, or else the one repository linked into the Windows home before,
// as for the other commands (see openRepository). So homeskillet.exe wsl link
// works from a WSL shell too, whose current directory is the distribution's.
func windowsRepository(inv invocation, distribution string) (string, error) {
	if !inv.repoGiven {
		homePath, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		home, err := canonicalDirectory(homePath)
		if err != nil {
			return "", fmt.Errorf("home: %w", err)
		}
		if err := trust.CheckLocation(home); err != nil {
			return "", fmt.Errorf("home: %w", err)
		}
		repo, _, _, err := openRepository(invocation{command: "wsl " + inv.sub, repo: "."}, home)
		return repo, err
	}
	repo, err := canonicalDirectory(inv.repo)
	// PowerShell can turn ~/dotfiles into a Windows path before homeskillet
	// sees it, so a clone meant to be in the distribution can arrive as one
	// that is not on Windows.
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("repository: %w\n  to name a clone inside %s, write it in quotes as '~/dotfiles', or in full as /home/you/dotfiles", err, distribution)
	}
	if err != nil {
		return "", fmt.Errorf("repository: %w", err)
	}
	if err := trust.CheckLocation(repo); err != nil {
		return "", fmt.Errorf("repository: %w", err)
	}
	return repo, nil
}

// copyCounts reads "added changed removed path", as mirrorCommand writes
// what a compare or an update found.
func copyCounts(line, distribution string) (counts [3]int, copied string, err error) {
	fields := strings.SplitN(line, " ", 4)
	if len(fields) != 4 {
		return counts, "", fmt.Errorf("the copy in %s gave %q", distribution, line)
	}
	for i := range counts {
		if counts[i], err = strconv.Atoi(fields[i]); err != nil {
			return counts, "", fmt.Errorf("the copy in %s gave %q", distribution, line)
		}
	}
	return counts, fields[3], nil
}

// existingCopy reads what comparing the clone with its copy found, says when
// the two differ, and how, and returns the copy and whether they do.
// previewing says a dry run is about to read the clone instead.
func existingCopy(compared, repo, distribution string, previewing bool, diagnostics io.Writer) (copied string, differs bool, err error) {
	found, named, _ := strings.Cut(compared, "\n")
	counts, copied, err := copyCounts(found, distribution)
	if err != nil {
		return "", false, err
	}
	total := counts[0] + counts[1] + counts[2]
	if total == 0 {
		return copied, false, nil
	}
	advice := "homeskillet wsl link updates it"
	if previewing {
		advice = "this shows what would happen once it is updated"
	}
	var text strings.Builder
	fmt.Fprintf(&text, "homeskillet: the copy of %s in %s differs from it (%d added, %d changed, %d removed); %s\n",
		displayPath(repo), distribution, counts[0], counts[1], counts[2], advice)
	for line := range strings.Lines(named) {
		what, name, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		fmt.Fprintf(&text, "  %-8s %s\n", what, name)
		total--
	}
	if named != "" && total > 0 {
		fmt.Fprintf(&text, "  and %d more\n", total)
	}
	_, err = io.WriteString(diagnostics, text.String())
	return copied, true, err
}

// reportUpdate reads what updating the copy did, "new path" for a first copy
// or the counts otherwise, says so, unless quiet, and returns the copy. A
// line every time, even when nothing changed, shows the update happened.
func reportUpdate(updated, repo, distribution string, diagnostics io.Writer, quiet bool) (string, error) {
	copied, created := strings.CutPrefix(updated, "new ")
	message := fmt.Sprintf("homeskillet: copied %s into %s\n", displayPath(repo), distribution)
	if !created {
		counts, path, err := copyCounts(updated, distribution)
		if err != nil {
			return "", err
		}
		copied = path
		message = fmt.Sprintf("homeskillet: updated the copy of %s in %s (%d added, %d changed, %d removed)\n",
			displayPath(repo), distribution, counts[0], counts[1], counts[2])
		if counts[0]+counts[1]+counts[2] == 0 {
			message = fmt.Sprintf("homeskillet: the copy of %s in %s is up to date\n", displayPath(repo), distribution)
		}
	}
	if quiet {
		return copied, nil
	}
	_, err := io.WriteString(diagnostics, message)
	return copied, err
}

// mirrorOptions returns the options of inv that decide where the copy goes,
// to pass on to mirrorCommand.
func mirrorOptions(inv invocation) []string {
	var options []string
	if inv.home != "" {
		options = append(options, "--home="+inv.home)
	}
	if inv.data != "" {
		options = append(options, "--data-dir="+inv.data)
	}
	if inv.root {
		options = append(options, "--allow-root")
	}
	return options
}

// sendCopy runs args in the distribution with the copy of repo (see
// mirror.Send) as their input, and returns what they print, trimmed. A
// failure to send says why before the receiver's error, which would only
// say the copy stopped short.
func sendCopy(ctx context.Context, runner wsl.Runner, repo string, args []string) (string, error) {
	reader, writer := io.Pipe()
	sent := make(chan error, 1)
	go func() {
		err := mirror.Send(ctx, writer, repo)
		_ = writer.CloseWithError(err) // always nil
		sent <- err
	}()
	output, err := runner.Output(ctx, reader, args...)
	// A receiver that stopped early reads no more, and Send must not wait.
	_ = reader.CloseWithError(errStopped) // always nil
	sendErr := <-sent
	if sendErr != nil && !errors.Is(sendErr, errStopped) {
		return "", sendErr
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(output), nil
}

// installWSL installs homeskillet's Linux build, of this version, in the
// distribution: the build --from names, as make cross makes it, or else this
// version's release, downloaded, checked against its attestation where gh can
// (see checkAttestation), and against its SHA256SUMS in the distribution too.
// The build is copied into a private temporary directory
// there, checked to be whole and to run as this version, and then installs
// itself with self install, as on any Linux, with the options given.
func installWSL(ctx context.Context, runner wsl.Runner, inv invocation, output, diagnostics io.Writer) error {
	machine, err := runner.Output(ctx, nil, "uname", "-m")
	if err != nil {
		return err
	}
	arch, err := wsl.Arch(machine)
	if err != nil {
		return err
	}
	current := version.Current().Version
	var program []byte
	var sum, unchecked string
	if inv.wsl.from != "" {
		program, err = readLinuxBuild(inv.wsl.from)
	} else {
		program, sum, unchecked, err = downloadLinuxBuild(ctx, current, arch, inv, diagnostics)
	}
	if err != nil {
		return err
	}
	dir, err := runner.Output(ctx, nil, "mktemp", "-d")
	if dir = strings.TrimSpace(dir); err == nil && (!path.IsAbs(dir) || !config.Printable(dir) || strings.ContainsRune(dir, ' ')) {
		err = fmt.Errorf("mktemp in %s gave %q", runner.Distribution(), dir)
	}
	if err != nil {
		return err
	}
	defer runner.Output(context.WithoutCancel(ctx), nil, "rm", "-rf", "--", dir) //nolint:errcheck // a temporary directory; failing to remove it changes nothing
	file := path.Join(dir, install.Binary)
	if err := placeBuild(ctx, runner, program, sum, file); err != nil {
		return err
	}
	versionOutput, err := runner.Output(ctx, nil, file, "version")
	if err != nil {
		return fmt.Errorf("the Linux build does not run in %s: %w", runner.Distribution(), err)
	}
	if have := versionOf(versionOutput); have != current {
		return fmt.Errorf("the Linux build is %s, and this is %s; install a Linux build of the same version", have, current)
	}
	kept, err := keptAnother(ctx, runner, file, current, sum, inv)
	if err != nil {
		return err
	}
	if kept != "" && inv.quiet {
		if _, err := fmt.Fprintln(diagnostics, "homeskillet: "+strings.TrimPrefix(strings.TrimSpace(kept), "note\t")); err != nil {
			return err
		}
	}
	installed, err := runner.Output(ctx, nil, append([]string{file, "self", "install"}, inv.wsl.forward...)...)
	if err != nil {
		return err
	}
	advice := "once it can be, homeskillet wsl install checks it"
	if inv.dryRun {
		advice = wouldInstall
	}
	notes := installNotes(installed, runner.Distribution(), func(dir string) bool { return onShellPath(ctx, runner, dir) }) +
		uncheckedNote(current, unchecked, advice) + kept
	if _, err := io.WriteString(output, notes); err != nil || inv.dryRun {
		return err
	}
	if err := selectInstalled(ctx, runner, file, current, inv, output, diagnostics); err != nil {
		return err
	}
	return recordWindowsBuild(ctx, runner, file, inv)
}

// keptAnother returns a note when the distribution already has version v, and
// that is not the build just downloaded, whose SHA-256 is sum: an installed
// version is never rewritten, so what was checked is not what would run there.
// With --require-attestation it is an error, before anything changes. It asks
// file, the download, with a dry run of the self install to come, which says
// whether v is there and where. It is "" for a build --from names.
func keptAnother(ctx context.Context, runner wsl.Runner, file, v, sum string, inv invocation) (string, error) {
	if sum == "" {
		return "", nil
	}
	// What it says is for this alone, so --quiet, which hides it, stays out.
	options := slices.DeleteFunc(slices.Clone(inv.wsl.forward), func(option string) bool {
		name, _, _ := strings.Cut(strings.TrimLeft(option, "-"), "=")
		return name == "quiet"
	})
	output, err := runner.Output(ctx, nil, append(append([]string{file, "self", "install"}, options...), "--dry-run")...)
	if err != nil {
		return "", err
	}
	there := unchangedProgram(output)
	if there == "" {
		return "", nil
	}
	have, err := hashInWSL(ctx, runner, there)
	if err != nil || strings.EqualFold(have, sum) {
		return "", err
	}
	kept := fmt.Sprintf("%s already has another build of %s, which stays, so the one just downloaded is not what runs there", runner.Distribution(), v)
	if inv.requireAttestation {
		return "", errors.New(kept + "\n  --require-attestation takes no build that was not checked. Nothing was changed")
	}
	return "note\t" + kept + "\n", nil
}

// hashInWSL returns the SHA-256 of file in the distribution, computed there.
func hashInWSL(ctx context.Context, runner wsl.Runner, file string) (string, error) {
	output, err := runner.Output(ctx, nil, "sha256sum", "--", file)
	if err != nil {
		return "", err
	}
	sum, _, _ := strings.Cut(strings.TrimSpace(output), " ")
	return sum, nil
}

// onShellPath reports whether the user's own shell in the distribution has dir
// on PATH, by starting it as a terminal does, so that it reads the startup
// files a terminal's shell reads, and asking for its PATH. A startup file that
// waits for an answer gets none and is stopped after a few seconds. A shell
// that cannot be asked, for that reason or any other, counts as not having it.
func onShellPath(ctx context.Context, runner wsl.Runner, dir string) bool {
	shell, err := runner.Output(ctx, nil, "printenv", "SHELL")
	shell = strings.TrimSpace(shell)
	if err != nil || !path.IsAbs(shell) || !config.Printable(shell) {
		return false
	}
	output, err := runner.Output(ctx, nil, "timeout", "--kill-after=1", "10", shell, "-l", "-i", "-c", "printenv PATH")
	return err == nil && hasDirectory(output, dir)
}

// recordWindowsBuild records in the distribution the Windows build that
// installed homeskillet there, so that homeskillet wsl run there hands over
// to it (see handOff) rather than to whatever homeskillet.exe comes first on
// PATH. wslpath, WSL's own, says where the distribution sees it, as wsl.conf
// can move Windows's drives.
func recordWindowsBuild(ctx context.Context, runner wsl.Runner, file string, inv invocation) error {
	program, err := windowsProgram()
	if err != nil {
		return err
	}
	seen, err := runner.Output(ctx, nil, "wslpath", "-u", program)
	if err != nil {
		return err
	}
	args := append([]string{file, windowsBuildCommand, program, strings.TrimSpace(seen)}, mirrorOptions(inv)...)
	_, err = runner.Output(ctx, nil, args...)
	return err
}

// windowsProgram returns the Windows build to record: the installed command
// in the home's .local\bin when it runs this program, so the record follows
// the version chosen on Windows, or else this program itself, such as a
// development build.
func windowsProgram() (string, error) {
	program, err := os.Executable()
	if err != nil {
		return "", err
	}
	// Without a home, there is no installed command to prefer.
	if home, err := os.UserHomeDir(); err == nil {
		layout, err := selfLayout(invocation{}, home)
		self, selfErr := filepath.EvalSymlinks(program)
		if err == nil && selfErr == nil && samePlace(layout.Command(), self) {
			return layout.Command(), nil
		}
	}
	return program, nil
}

// selectInstalled makes the command in the distribution run current, the
// version just installed there, which is what wsl install is for: the other
// wsl commands need the two to match. self install leaves a pinned version
// running, and otherwise follows latest, which may rank another build above
// this one, as a clean build ranks above a +dirty build of the same version.
// So it follows latest again when current is latest, which also undoes an
// old pin, and pins current otherwise, saying why.
func selectInstalled(ctx context.Context, runner wsl.Runner, file, current string, inv invocation, output, diagnostics io.Writer) error {
	var location []string
	for _, option := range inv.wsl.forward {
		if strings.HasPrefix(option, "--home=") || strings.HasPrefix(option, "--prefix=") ||
			strings.HasPrefix(option, "--data-dir=") || option == "--allow-root" {
			location = append(location, option)
		}
	}
	listing, err := runner.Output(ctx, nil, append([]string{file, "self", "list"}, location...)...)
	if err != nil {
		return err
	}
	target := current
	for line := range strings.Lines(listing) {
		fields := strings.Split(strings.TrimSuffix(line, "\n"), "\t")
		if len(fields) >= 2 && fields[0] == current && slices.Contains(strings.Split(fields[1], ", "), install.Latest) {
			target = install.Latest
		}
	}
	if target != install.Latest && !inv.quiet {
		if _, err := fmt.Fprintf(output, "note\twsl install pins %s in %s, since the wsl commands need it to run there; homeskillet use latest there follows the newest again\n",
			current, runner.Distribution()); err != nil {
			return err
		}
	}
	args := append([]string{file, "self", "use", target}, inv.wsl.forward...)
	return ranInWSL(runner.Run(ctx, nil, output, diagnostics, args...))
}

// placeBuild writes program to file in the distribution and makes it
// executable, after checking that it arrived whole: its size, and, for a
// download, its SHA-256 against sum, computed there.
func placeBuild(ctx context.Context, runner wsl.Runner, program []byte, sum, file string) error {
	if _, err := runner.Output(ctx, bytes.NewReader(program), "dd", "of="+file, "bs=1M", "status=none"); err != nil {
		return err
	}
	size, err := runner.Output(ctx, nil, "stat", "--format=%s", "--", file)
	if err != nil {
		return err
	}
	if strings.TrimSpace(size) != strconv.Itoa(len(program)) {
		return fmt.Errorf("the Linux build arrived in %s incomplete; nothing was installed", runner.Distribution())
	}
	if sum != "" {
		got, err := hashInWSL(ctx, runner, file)
		if err != nil {
			return err
		}
		if !strings.EqualFold(got, sum) {
			return errors.New("the downloaded Linux build does not match the release's SHA256SUMS; nothing was installed")
		}
	}
	_, err = runner.Output(ctx, nil, "chmod", "0700", "--", file)
	return err
}

// readLinuxBuild reads the Linux build at name, for wsl install --from. It
// must pass the rules for a program homeskillet installs (see
// trust.CheckProgram) and be a Linux executable.
func readLinuxBuild(name string) ([]byte, error) {
	name, err := expandHome(name)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(name) //nolint:gosec // G304: the build the user named, checked by trust.CheckProgram before it is read
	if err != nil {
		return nil, err
	}
	defer file.Close() //nolint:errcheck // opened only to read; closing it cannot lose anything
	if err := trust.CheckProgram(file); err != nil {
		return nil, err
	}
	program, err := safefile.ReadAll(file, maxProgram)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if !bytes.HasPrefix(program, []byte("\x7fELF")) {
		return nil, fmt.Errorf("%s is not a Linux build; make cross builds one as bin\\homeskillet-linux-amd64", name)
	}
	return program, nil
}

// downloadLinuxBuild downloads this version's Linux build for arch, checks it,
// and returns it with the SHA-256 the release's SHA256SUMS lists for it, which
// placeBuild checks again in the distribution, and why its attestation was not
// checked, or "" (see attested). Only a release has builds to download.
func downloadLinuxBuild(ctx context.Context, current, arch string, inv invocation, diagnostics io.Writer) (program []byte, sum, unchecked string, err error) {
	name := releaseFile("linux", arch)
	if !release(current) {
		return nil, "", "", fmt.Errorf("this is a development build, %s, with no release to download; build one for Linux with make cross, then:\n"+
			"  homeskillet wsl install --from bin\\%s", current, name)
	}
	from, err := newDownloader()
	if err != nil {
		return nil, "", "", err
	}
	dir, err := os.MkdirTemp("", "homeskillet-wsl-")
	if err != nil {
		return nil, "", "", err
	}
	defer os.RemoveAll(dir) //nolint:errcheck // a temporary directory; failing to remove it changes nothing
	if sum, err = downloadRelease(ctx, from, current, name, dir); err != nil {
		return nil, "", "", err
	}
	file := filepath.Join(dir, name)
	if unchecked, err = checkDownload(ctx, from, build{version: current, sum: sum, file: file, dir: dir}, inv, diagnostics); err != nil {
		return nil, "", "", err
	}
	if program, err = safefile.Read(file, maxProgram); err != nil {
		return nil, "", "", err
	}
	return program, sum, unchecked, nil
}
