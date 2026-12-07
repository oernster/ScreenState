# Testing

How ScreenState is tested, what the gate checks and what only a real desktop
can settle. Every command is PowerShell, run from the repository root.

## Before the first run: allow Go's build directory

`go test` links one unsigned executable per package into Go's scratch
directory and runs it from there. Malwarebytes scores a freshly written
unsigned executable in a temporary directory as `Malware.AI` and quarantines
it, which stops the suite running at all. Measured on this project on
2026-09-20: one package's test binary was taken five times in six minutes.

Give Go a scratch directory of its own, which nothing else writes to, then
allow that folder. `GOTMPDIR` is empty until it is set, so set it once:

```powershell
go env -w GOTMPDIR="$env:LOCALAPPDATA\Temp\go-tmp"
New-Item -ItemType Directory -Force "$env:LOCALAPPDATA\Temp\go-tmp"
```

`go env GOTMPDIR` then names the folder to allow in the anti-virus product's
allow list.

This is a transient build output, never a shipped artefact. Nothing this
project ships is ever put behind an exclusion.

**A quarantine mid-run cannot pass as a green suite.** A test binary taken
while it runs makes `go test` report its package `ok` with no test in it, so
the gate would go green over a package it never exercised. `test.ps1` lists
every package that owns test files, watches each one start at least one test,
then fails naming any that ran none.

## The gate

```powershell
./test.ps1
```

`build.ps1` runs it before it builds anything and has no switch to skip it. In
order:

1. `gofmt -l .` must list nothing.
2. `go vet ./...` must pass.
3. staticcheck must report nothing. It is fetched through `go run` rather than
   installed. `./test.ps1 -Quick` skips this one step while working.
4. `GOOS=linux go build ./...`: the whole module must still build for a
   platform that is not Windows.
5. The suite with the race detector, built with cgo on.
6. The suite as the product ships, with cgo off, measuring coverage.
7. Every function in `internal/domain` and every function in
   `internal/application` must be exercised by at least one test.

Two suite runs, because they cannot be one: the race detector needs cgo (and
with it a C compiler) while the binary that ships is built without it. Running
only one would leave the other configuration untested.

It ends with `All checks passed.` Trust the exit code rather than the text;
read it from a process of its own:

```powershell
pwsh -NoProfile -File ./test.ps1; $LASTEXITCODE
```

`0` means every step passed. A failing step stops the script by throwing its
reason, which is why the gate runs in a process of its own here: run as
`./test.ps1; $LASTEXITCODE` in the same session, the throw ends the whole line
before `$LASTEXITCODE` is read. Read afterwards, it still holds whatever the
last native command left, which can be `0` (measured 2026-09-22). `build.ps1`
is not affected: the throw stops it as it should.

### The coverage floor

`internal/domain` and `internal/application` are each held at 100% of their
functions: the gate reads `go tool cover -func` and fails naming the package
when any function in it has no statement a test reached. It is a floor on
functions, not on statements; measured statement coverage is 100.0% for the
domain and 97.5% for the application. They are the layers a machine can
exercise with no filesystem, no clock and no desktop, so a function nothing
calls there is a decision nobody made.

Infrastructure is deliberately not floored. Its Windows half needs a real
desktop, a real registry and real windows to move; a number over those would
either mean nothing or push the tests into asserting whatever happened to be
on screen. What it does have is listed below.

## What the tests prove

### The rules about a profile

`internal/domain` holds what a profile is and what a placement means, with no
I/O and no clock: `profile_test.go` covers identities, placements, entries,
a profile's name, the default marking and telling two displays of one model
apart; `geometry_test.go` the rectangles, the window states and the stored
spelling of each kind. `recognises_test.go` holds the rule that a packaged application
is still recognised once an update has moved its path; both sides must carry
the same model id. `naming_test.go` holds what the manager calls an application,
one case per kind of identity measured in appendix E: PigeonPost from its path,
Discord from the program its updater starts rather than from the updater,
Claude from its model id rather than its lower-case file. `stacking_test.go`
holds when a profile's ranks make a stacking order: none at all is an answer,
distinct positive ranks are one (gaps allowed), a shared, missing or
non-positive rank says why it cannot be used; renumbering keeps the order.

### The decisions

`internal/application` is the largest suite, because every decision lives
there behind an interface and every failure can therefore be caused on demand
with a hand-written fake. It covers the capture and what it leaves out (a
window that is not shown makes no entry; ScreenState records nothing of
itself), the restore and its lifecycle, stopping a restore part way, starting
applications and opening every window a profile records, placing a packaged
application's window after an update has moved its path, two programs of one
package each keeping their own window with no window claimed by two entries
(`restore_packaged_test.go`), waiting for a window
that has not appeared, the ceiling the user chooses, putting away the windows a
profile does not name with no window title reaching the log, waiting after the
requests to close for the windows asked alone (a window that appears later
does not hold the restore), putting away the windows a profile does not name
that arrive once a sign-in restore has said ready, each dealt with once, past
the first click until Windows has finished starting the sign-in applications,
none after that and none after Apply or a stopped restore, with the first click
ending it where the start-up cannot be heard (`restore_late_test.go`), the
progress reading, the
splash's words, the wait for the taskbar flashing to end, the click sent to the
taskbars and the buttons built afresh, watching the desktop after a restore,
the report, the tray, the manager's list with a profile it cannot read, what an
entry shows (its name, file and size), naming each display by where it sits
(`display_names_test.go`: the reference machine's four displays, a single one,
rows, columns and stacks, a tie decided by the primary, a display not connected,
displays that cannot be read), a restore keeping each display's name when a
display comes or goes (`restore_names_test.go`), the report and the log saying
which display a position meant, the stacking order (a capture ranking the
profile's own windows, an order that cannot be read or changed while it was
read; a restore putting the order back last, a window refusing its restack, a
ranked window missing, the user having taken over, no ranks and ranks that
cannot be used: `capture_stacking_test.go`, `restore_stacking_test.go`),
profile naming and marking, the sign-in entry, the update check and the failure
wording.

There are no mocking libraries. The fakes are written by hand, in
`fakes_test.go`, `fakes_desktop_test.go`, `fakes_stacking_test.go` and
`fakes_store_test.go`, with fields
that inject failures; `fixtures_test.go` holds the windows and profiles the
tests share.

### The infrastructure that can be exercised

| Package | What its tests use |
|---|---|
| `store` | a real temporary directory: round trips, the default marking, a profile that is not there, a broken file that costs only itself, a profile in a newer format left alone, a store that cannot be read or has gone away, an interrupted write that must leave the old file whole, a rank written with its placement and left out where there is none, a file without ranks read as holding none, shared ranks still loading; a file renamed or copied by hand named rather than offered or applied at sign-in, two files holding one name, two names the manager tells apart never sharing a file (the file name checked against `strings.EqualFold`), a file named the way an earlier release named it still its profile, a new profile never written over another file, a file stating no format or an entry not saying whether it runs refused (`identity_test.go`, `decode_test.go`) |
| `settings` | the same, for `settings.json`: what a file that says nothing means (the update check on, unnamed windows minimised rather than closed, no ceiling chosen), the ceiling kept beside the other settings, a damaged file or a ceiling that is not a duration reported as a fault rather than read as the defaults |
| `runlog` | a real log file, its header and its steps; a run keeping the 10 most recent restores with the header of each one's run; a long log of fewer restores kept whole |
| `clock` | the real clock the application layer is given through its `Clock` port |
| `instance` | a real named mutex |
| `win32` | the naming rules, the stacking-order rules (the nearest real window above, the walk down from the top, the highest of several windows, a restack chaining beneath the last window that moved) and the rule that a click on a splash is not the user taking over, on any platform; behind a build tag, the probes that read the real desktop (its windows, a running application and a press on the taskbar traced to its top-level window), the flash series worked out from the machine's settings and a taskbar button added or taken away waking the watch a restore waits on; the shell's RunOnce finish heard from the event log, a process ending heard and a process the shell did not start refused (`startup_windows_test.go`); behind the same tag and skipped unless `SCREENSTATE_DESKTOP_PROBE` is set, `TestMaximisingDoesNotActivate`, which opens two windows of its own and places one maximised to prove the placing does not activate it; `TestPlacingKeepsTheStackingOrder`, which puts one of its windows behind the other and places it normal then maximised to prove it stays behind; in `restack_windows_test.go`, the stacking order read with the window on top first, a restack putting a recorded order back and a restack that activates nothing, against a control that does |
| `setup` | the version comparison, the payload extraction with its fence against an archive entry that climbs out of the install directory, copying and removing trees, the install and state directories and the sign-in entry; the installed agent told from a program of the same name elsewhere, by path and against the real process table with the test's own process (it reads the table and ends nothing) |
| `internal/ui` | the splash: its palette read from `theme.css`, its logo reduced from the master and how it hears input; the tray's attention badge, drawn in the theme's colours in the corner over the artwork; the icon Windows builds from it once per theme |

`startup` and `update` have no tests of their own: they are the registry and
the network. `window` has one, skipped unless `SCREENSTATE_DESKTOP_PROBE` is
set: `TestAGreyedCloseIsNotAGuard` opens a window of its own and records that a
greyed Close still reaches it, which is why a dialog's modality is held in the
facade rather than there. `internal/product` has none either: it
is two constants and a class name, held to one home by a structural test. What can be decided about them was
moved into `internal/application`, which is tested; what is left is the call
itself. Which screen the setup program shows is decided in its page and in
`installer/app.go`, neither of which has a Go test; it is checked by hand.

### The wire between the program and its pages

Neither page has a build step, so nothing compiles or type checks them.
Structural tests stand in for that, holding three rules: a page may name only
fields the struct behind a record carries, whether it reads them off an answer
or writes them into a record it sends; it may call only methods the program
actually binds; it may not write the product's name down anywhere. Both pages
are held to all three. The first rule works because each record is held under
one variable name of its own on its page, which `wire_records_test.go` lists
beside the struct it stands for; the test fails too where a name is no longer
read at all, so renaming a variable cannot leave a record unchecked in silence.
A record read under some other name is not seen, which is the rule's one limit. Every script and stylesheet in the manager's page
directory must be loaded by its `index.html`; every file that page loads must
be there.

The facade's own test, `wire_test.go`, holds the other rule that the page
depends on: no list may reach a page as `null`. A nil slice is marshalled as
null rather than as an empty array, which a page then reads a length from and
throws, leaving the window on the panel it was waiting with. That was a real
defect, on 2026-09-20, on a capture that found nothing unreadable.

Two more facade tests sit beside it. `window_test.go` holds FR-048: a sign-in
start leaves the window off screen, a start by hand takes the keyboard and
closing the manager puts the window back off screen. It also holds the dialogs'
modality: a close from the window's frame is refused while a dialog is open,
hides the window once it has gone and never stands in the way of a quit. `capture_test.go` carries
FR-011 across the wire against the real store in a temporary directory: an
application unticked in the review is never saved.

### The structure

`tests/structural` parses the source and fails on a layer violation, an
impure domain, a second composition root, a Go or page file over 400 lines or
in the band just below it, an undocumented exported type, a program ended above
infrastructure, an application started in front, a decision that is not
portable, a timing value with two homes, the product's name written twice, a
page naming the product, a field a page names that its record does not carry, a
call to a method nothing binds, a manager script or stylesheet nothing loads and a shared asset that has
drifted from its master in `assets/`.

## What the tests never do

- **Move a window they did not make.** Nothing in the suite arranges the
  desktop of the machine running it. The six tests that open windows,
  `TestMaximisingDoesNotActivate`, `TestPlacingKeepsTheStackingOrder`, the
  three in `restack_windows_test.go` and `TestAGreyedCloseIsNotAGuard`, each
  make one or two of their own and touch no other; they take the front, so they are skipped unless
  `SCREENSTATE_DESKTOP_PROBE` is set.
- **Reach the network.** The update check is tested against a fake release
  source; the real one is exercised by hand.
- **Touch the real profiles, settings or log.** Tests work in temporary
  directories.

## Running part of the suite

```powershell
go test ./internal/domain/...
go test -run TestAnUnreadableWindowIsNamedRatherThanDropped -v ./internal/application
go test -cover ./internal/infrastructure/store
$env:SCREENSTATE_DESKTOP_PROBE = '1'; go test -run 'TestMaximisingDoesNotActivate|StackingOrder|Restack' -v ./internal/infrastructure/win32
```

The last opens windows of its own and takes the front; clear the variable
afterwards with `Remove-Item Env:\SCREENSTATE_DESKTOP_PROBE`.

## Checked by hand

Some requirements need a real desktop, a real sign-in or a real release feed.
They are checked by hand on the reference machine in a real build; what was
measured while each was built is recorded in its rationale in `REQUIREMENTS.md`.

See also [DEVELOPMENT.md](DEVELOPMENT.md) for building it and
[ARCHITECTURE.md](ARCHITECTURE.md) for the invariants each structural test
guards.
