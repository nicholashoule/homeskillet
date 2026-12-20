# Changelog

What changed for people using homeskillet in the latest release, and what is coming in the next. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), without dates, as each release's tag records when it was made,
and versions follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html). A version's section becomes its release
notes on GitHub, so entries say what you can now do, not what was committed; earlier releases are linked at the bottom
([docs/release.md](docs/release.md#the-changelog)).

## [Unreleased]

### Added

- `homeskillet update`, `install VERSION`, and `wsl install` check that homeskillet's own release workflow built the
  download, from that release's tag, when the GitHub CLI, `gh` 2.68 or later, is installed; it needs no sign-in. A
  download that fails the check is not installed. When it cannot be checked, as without `gh`, the release is installed
  as before, and a note says why and how to check it yourself; `--require-attestation` installs nothing then (#55).

## [0.7.0]

homeskillet 0.7.0 handles more of what goes wrong in daily use: links follow a clone you moved, `setup` no longer takes
what you typed during one step as the answer to the next, dry runs under `homeskillet wsl` show what would really
happen, and more errors say what to do next. A script that tests for an exit status of exactly 1 may need a change: a
mistake in the command line now exits with 2.

### Added

- Move your clone, then run `homeskillet link` from its new place: its links now point there. They were reported as
  conflicts before. Without a repository named, the other commands now say that it is gone and how to link it (#38).
- Move a Windows clone you linked into WSL, then run `homeskillet wsl link` from its new place: its links in WSL follow
  too. homeskillet leaves its old copy of the clone in WSL, and says where it is, so you can delete it (#47).
- `homeskillet check` points out, in a note that fails nothing, a setup step that names a file under `home/` the
  repository does not have, such as a misspelled script, and a step that is offered on every run (#35, #46).
- `homeskillet update` on Windows ends by naming `homeskillet wsl install` where there is a WSL distribution, since
  homeskillet there must be the same version (#39).

### Changed

- A mistake in the command line, such as an unknown command or option, exits with 2, and everything else that fails
  with 1 as before. A script that checks for exactly 1 after such a mistake needs a change (#42).
- When a setup step fails, the error names the steps that were not reached and how to run them without it (#36).
- A blocked `link` or `status` says how many conflicts or absent sources stop it, and what to do about each (#40).
- `link` and `unlink` in a script say on standard error when there was nothing to do, unless `--quiet`. What they print
  for scripts to parse is the same (#44).
- A repository or home that does not exist is named as you wrote it, without the name of a system call (#45), and
  `homeskillet setup dotfiles`, where `dotfiles` is a directory here, says to write `./dotfiles` in every case (#41).

### Fixed

- At a terminal, only what you type after a question answers it. A `y` or Enter typed while a setup step was still
  running approved or declined the next step, which you had not been shown (#33).
- `homeskillet wsl link`, `unlink`, and `setup` with `--dry-run` show what the command would do with the clone as it is
  now. They showed the copy in WSL as it was before, so files you had added or removed were left out. They and `wsl
  status` also name the first files that differ (#34).
- `setup` says so when a step succeeds but what its `creates` or `provides` names is still missing, as when the manifest
  has a wrong path. It said only that the step ran, and offered it again next time (#37).
- `homeskillet wsl install` asks your shell in the distribution whether `~/.local/bin` is on `PATH`, and leaves out the
  note about adding it when it is (#43).

## Earlier Releases

Each release keeps its notes on its GitHub Release; see [all
releases](https://github.com/nicholashoule/homeskillet/releases).

- [0.6.1](https://github.com/nicholashoule/homeskillet/releases/tag/v0.6.1): `init` writing its whole starter manifest
  with the JSON encoder.
- [0.6.0](https://github.com/nicholashoule/homeskillet/releases/tag/v0.6.0): a `C:\` with Modify for signed-in users no
  longer stopping every command on Windows, and `--allow-open-profile`.
- [0.5.1](https://github.com/nicholashoule/homeskillet/releases/tag/v0.5.1): `install` putting its folder on the Path on
  Windows, and one-line errors when permissions are too open.
- [0.5.0](https://github.com/nicholashoule/homeskillet/releases/tag/v0.5.0): help for each command, `info` and `term`,
  removing several versions at once, one color standard, and a guided start.
- [0.4.0](https://github.com/nicholashoule/homeskillet/releases/tag/v0.4.0): `prepare`, `list` and `list-remote`, `update`
  following latest, and one-line failures with `--verbose`.
- [0.3.1](https://github.com/nicholashoule/homeskillet/releases/tag/v0.3.1): the note that a newer release is available,
  `install VERSION`, and checked install steps for Windows and Go.
- [0.3.0](https://github.com/nicholashoule/homeskillet/releases/tag/v0.3.0): `homeskillet update`, `self releases`, the
  `update`, `install`, and `use` commands, and the website.
- [0.2.0](https://github.com/nicholashoule/homeskillet/releases/tag/v0.2.0): native Windows and WSL support, `bootstrap.json`,
  `check`, and `backups`.
- [0.1.1](https://github.com/nicholashoule/homeskillet/releases/tag/v0.1.1): the first release, for Linux and macOS.

[Unreleased]: https://github.com/nicholashoule/homeskillet/compare/v0.7.0...HEAD
[0.7.0]: https://github.com/nicholashoule/homeskillet/releases/tag/v0.7.0
