# Proctor

Proctor for Git: a small, local devops tool for a solo developer whose code is mostly written by coding agents.

**Nothing lands on main unless a machine checked it, and the proof is stored in git.**

Each project gets a local bare repository, the "gate", which is the only remote the agents can push to. When a push arrives, the gate checks out the pushed commit in a clean worktree and runs the project's checks. If they fail, the push is rejected. If they pass, the gate records the result against the commit and mirrors the accepted history to GitHub, which serves as a read-only archive.

## Status

The local gate works: setup, checks on every push to `main`, `proctor check` and `proctor land` for branches and pull requests, your sign-off on protected files, recorded results, and a copy on GitHub.

## Install

On macOS and Linux:

```sh
curl -fsSL https://raw.githubusercontent.com/dijgrid/proctor/main/install.sh | sh
```

On Windows, in PowerShell:

```powershell
irm https://raw.githubusercontent.com/dijgrid/proctor/main/install.ps1 | iex
```

This downloads the latest [release](https://github.com/dijgrid/proctor/releases), compares its checksum and puts `proctor` in `~/.local/bin`, or in `%LOCALAPPDATA%\Programs\proctor` on Windows.

**To upgrade,** run the same line again. The command stays in the same place, so existing gates use the new version right away.

You also need Git 2.31 or later, and OpenSSH 8.1 or later for approvals. On Windows, use [Git for Windows](https://gitforwindows.org), which includes OpenSSH and the shell that runs the checks.

The downloads are not signed. macOS blocks an unsigned file that was downloaded with a browser, but not one that the line above downloaded. Windows computers with Smart App Control turned on can refuse to run it either way. With Go 1.25 or later you can build it yourself: `go install github.com/dijgrid/proctor/cmd/proctor@latest`.

## Use

In a project that has a `main` branch:

```sh
proctor init            # creates the gate and adds it as the remote "gate"
```

List the checks in `.proctor/checks`, one `name: command` per line, and commit the file:

```
lint: npm run lint
test: npm test
```

The check file is protected, so approve it before the first push: `proctor approve`, then `git push gate main`.

Setup also tells coding agents how to work with the gate, in a marked section of `AGENTS.md`. `CLAUDE.md` gets the same, or a pointer to `AGENTS.md` if there is no `CLAUDE.md` yet. Commit both. A file that already mentions Proctor is left alone, and running `proctor init` again brings the marked section up to date.

Then work as usual:

```sh
proctor check           # test the current branch as the gate would
proctor check feature   # test any other branch
proctor land            # merge the current branch with main and land it, if it passes
proctor land feature    # land any other branch
proctor land 407        # land pull request 407 from GitHub
proctor status          # what is landing now, and how the last push went
```

A plain `git push gate main` does the same as `proctor land` on a branch that has the latest `main` in it.

An agent can also work in its own clone of the gate, where the gate is `origin`. Gates live in `~/.proctor/gates`; set `PROCTOR_HOME` to keep them elsewhere. If you move or reinstall `proctor`, run `proctor init` again in the project.

### What the gate does

* **Pushes to `main`** are checked in a clean checkout before `main` moves. If a check fails, the push is refused. Deleting `main` or dropping commits from it is always refused.
* **Other branches and tags** are stored without being checked.
* **`proctor check`** makes the same clean checkout of a branch's latest commit, after merging in the current `main`. Uncommitted changes are left out.

### Landing

`proctor land` merges the branch into the gate's latest `main`, in a clean checkout, and pushes the result to the gate. Your own branches and files stay as they are. If `main` moves in the meantime, it starts over with the new one.

* **It runs in the background,** and the command only shows its output. If the command is cut off, as coding agents' tools do after a few minutes, the landing goes on. `proctor status --wait` or the same `proctor land` picks it up again, and `proctor land --stop` stops it. The computer has to stay awake.
* **Merges** carry your Git name and email address. They are not signed, because nobody may be there to unlock the key.
* **Pull requests** come from the GitHub repository that the gate copies to. GitHub marks one as merged when the copy arrives there. Proctor can't see which branch a pull request is for or whether it is still open, so check that first.

### Results

The gate records every push to `main` that it accepts as a [git note](https://git-scm.com/docs/git-notes) on the commit, in `refs/notes/proctor`. After `git fetch gate`, `git log` shows it under the commit message:

```
Notes (proctor):
    Result: passed
    Checked: 2026-12-26T05:30:00Z
    Duration: 14.8s
    Check: lint passed in 1.2s
    Check: test passed in 13.6s
    Log: 20261226-053000-…
```

If a push has several commits, the checks run on the last one, and that is where the note goes. A clone of the gate doesn't fetch notes until you run `git config --add remote.origin.fetch '+refs/notes/proctor*:refs/notes/proctor*'` and `git config notes.displayRef 'refs/notes/proctor*'` in it.

The gate doesn't repeat checks that just passed. If `proctor check` passed on the same commit, with the same `main`, in the last 24 hours, a push lands without running them again. The note then has a `Reused` line. A branch that lacks the latest `main` is always checked again, because landing it makes a new merge.

The full output of the checks is in the gate, in `runs/<log>`. So are the results of refused pushes, whose commits never enter the repository. The gate deletes both after 90 days. The notes stay. When `proctor check` fails, it keeps its full output for as long and says where.

### The copy on GitHub

After a push lands on `main`, the gate copies `main` and the results to GitHub. Other branches and tags are not copied. Nothing on GitHub is ever overwritten.

`proctor init` uses the project's GitHub remote, and tests that it can push there without sending anything. Choose another with `proctor init --mirror <remote or address>`, or turn it off with `proctor init --mirror off`.

* **Sign-in:** the gate pushes with the git settings of the project where you ran `proctor init`, so whichever GitHub account and credential that project uses is used here too. Proctor stores no credential. It can't answer a password or passphrase prompt, so the sign-in has to work without one.
* **If GitHub can't be reached,** the push still lands and the output says that the copy is behind. The next push to the gate, on any branch, tries again. `proctor mirror` does it right away.
* **If GitHub's `main` has commits that the gate lacks,** copying stops until you merge them and push the result to the gate.
* **GitHub Actions** workflows still run when the copy arrives. Setup points that out but does not turn them off, because some projects deploy from them.

### Protected files

An agent must not be able to pass by weakening the checks. The gate refuses any push to `main` that changes a protected file until you approve that exact change:

```sh
proctor approve feature   # shows the change, then asks for your passphrase
```

Everything in `.proctor` is protected. List more files and directories in `.proctor/protected`, one per line, such as scripts that the checks call:

```
scripts/ci/
Makefile
```

* The first `proctor approve` creates an SSH key for approvals, in `~/.proctor/approval_key`. The gate keeps its own copy of the public key. A push cannot change it.
* An approval covers one change, from what is on `main` to what the branch makes of it. It stays valid while other work lands, and stops counting if the protected files change again on either side.
* The passphrase is asked for every time. `proctor approve` ignores ssh-agent, and refuses to run if the key is loaded there, because an agent could then sign without you. Don't store the passphrase in the macOS keychain or in a file.
* On Windows, run it in Windows Terminal, PowerShell or cmd.

A file that a check depends on is only protected if you list it. With `test: npm test`, for example, an agent can still change what `npm test` does in `package.json`.

**Lost keys:** delete `approval_key` and `approval_key.pub` in `~/.proctor`, and the file `approvers` in each gate. The next `proctor approve` creates a new key.

### How checks run

* They run in order from the root of the checkout, and stop at the first failure.
* Only one landing runs at a time on a computer, whatever its project, so that landings don't slow each other down or collide. The others wait for their turn. A push whose `main` moved while it waited is refused right away, and `proctor land` then merges the new `main` and tries again.
* Every command runs as `sh -e -c "<command>"` on macOS, Linux and Windows, so one file works on all three. A command that needs PowerShell can call it.
* Files have the line endings they were committed with, whatever `core.autocrlf` says, so checks see the same files on every system. If a project needs CRLF for a file, set `eol=crlf` in `.gitattributes`.
* If Proctor is interrupted or killed, it stops the running check with every program it started, and deletes the checkout. The programs get 10 seconds to end by themselves, except on Windows. A checkout that is still left, after a power cut for example, is deleted the next time Proctor makes one.
* `CI=true` is set, as on most CI services.
* `PROCTOR_COMMITS` names the commits that would land, for checks that have rules about commits: `git log $PROCTOR_COMMITS`. `PROCTOR_BASE` is the commit `main` is at, or empty if there is no `main` yet.

#### Private email addresses

GitHub can refuse commits that show an email address you keep private. By then they are on the gate's `main`, so copying stops there. This check refuses them earlier:

```
emails: ! git log --format='%ae%n%ce' $PROCTOR_COMMITS | grep -vE '^noreply@|@users\.noreply\.github\.com$'
```

It lets only GitHub's noreply addresses and those of bots such as `noreply@example.com` through, so it doesn't suit a project where others commit with their own addresses.

#### PlanFS

If a project has a `.planfs` folder, `proctor init` adds a check that every new commit names an open [PlanFS](https://github.com/dijgrid/planfs) task. It needs PlanFS 1.6.0 or later. Commits that are already on `main` at setup are not checked. To turn it off, put a `#` in front of the line in `.proctor/checks`.

#### Submodules and Git LFS

The checkout is a new repository with no remotes. A project with submodules can fetch them in its first check, if their URLs are absolute.

Projects with Git LFS need [`git lfs`](https://git-lfs.com) installed on the computer with the gate. `proctor init` copies the files on `main` to the gate, a push brings the new ones, and they go to GitHub before the commits that need them. The gate keeps its own copy of these files, so allow for the disk space.

### Known limits

* An agent that runs as your own user can get around the gate. It could change the gate's files, including the key it accepts and the passes it reuses, or push to GitHub directly with your sign-in. The gate stops accidents and shortcuts, not a determined agent. To close the most likely shortcut, send pushes to `origin` to the gate with the command that `proctor init` prints.
* On macOS and Linux, a program that a check puts in a process group of its own, as daemons do, keeps running if Proctor is interrupted.
* `proctor check` doesn't wait for its turn, so its checks can collide with those of a landing over ports, containers or databases.

## Develop

```sh
go test ./...
```

The tests build the command and push to real gates in temporary directories. The command's name is set in `internal/app/app.go` and by the directory `cmd/proctor`.

To make a release, run `scripts/release.sh v0.1.0` on an up-to-date `main`. It builds the downloads for every system and prints the command that publishes them.

## License

[MIT](LICENSE)
