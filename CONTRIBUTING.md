# Contributing

Bug reports, ideas and code are welcome. This is a hobby project, so an answer can take a few
days.

- **A bug or an idea:** open an [issue](https://github.com/pullasuti/luna-clockd/issues/new/choose).
- **Code:** a small fix can come straight as a pull request. For anything bigger open an issue
  first, so that it's clear how it should work before you spend an evening on it.
- **Another clock model:** [docs/porting.md](docs/porting.md) lists what clockd needs from the
  hardware.
- **Unlocking the clock** has its own repository:
  [luna-unlock](https://github.com/pullasuti/luna-unlock).

## Build and test

You need Linux, git, Go and Node.js (it checks the web UI's scripts). You don't need a clock.

- Go 1.21 or newer is enough: it downloads the version `satellite/go.mod` names. Where a
  distribution has switched that off, set `GOTOOLCHAIN=auto`.
- The tests use Linux calls and don't build on macOS or Windows: use a container or a virtual
  machine there.

```sh
git clone https://github.com/pullasuti/luna-clockd
cd luna-clockd
satellite/release-check.sh --quick
```

GitHub runs the same on your pull request: gofmt, vet, the tests, the web UI's scripts, the
terminal UI's screens, the lists of licences and helper programs, and the builds. The first run
takes a few minutes. What each step said is in `satellite/build/release-check/`.

While you work, in `satellite/`:

```sh
go test ./internal/alarms            # one package
go test ./internal/tui -update       # after changing a terminal UI screen, then look at the diff
go test ./internal/config -update    # after adding a setting: the web UI mock's copy of the defaults
tools/licenses/gen.sh                # after changing go.mod
tools/build-helpers.sh --update apmd # after changing a helper program or its build script
```

The last one needs [zig 0.16.0](https://ziglang.org/download/). Without it, say so in the pull
request: that check stays red until the maintainer has built the helper.

### The web UI without a clock

```sh
python3 satellite/tools/uimock/uimock.py
```

This serves the web UI with made-up answers on http://localhost:8791. It reads the pages from
`satellite/internal/web/ui/` on every request: edit, then reload. The terminal UI works with it
too, from `satellite/`:

```sh
go run ./cmd/clocktui http://localhost:8791
```

### On your clock

```sh
satellite/install-clock.sh --build
```

This builds clockd and installs it over adb; settings and helper programs already on the clock
stay ([details](DETAILS.md#building-and-the-install-package)). Your own build needs no
signature. To go back to the latest release:

```sh
satellite/install-clock.sh --latest --allow-downgrade
```

## What makes a change easy to take

- **One thing per pull request,** with a test where a test can show it.
- **Commits stay as you made them,** under your name. The message says what changes and why.
- **Leave the version number and CHANGELOG.md alone:** both are added when the change goes in.
- **A new setting keeps today's behaviour** until somebody changes it.
- **Local first:** nothing new contacts the internet unless the user switches it on, and what
  works without Home Assistant keeps working without it.
- **It's a small device:** 480 MB of memory, and flash storage that wears out and can't be
  replaced. Write to `/data` when something changed, not on a timer; short-lived data goes to
  `/tmp`.
- **clockd is one static Go program,** without cgo. A new dependency needs a good reason.
- **The web UI** is plain HTML, CSS and JavaScript without a build step; its rules are in
  [docs/ui-design.md](docs/ui-design.md).
- **Scripts in `satellite/device/`** run on the clock, in its old busybox `sh`.

## No private data

A clock's log, settings and dumps hold your Wi-Fi's name, addresses, keys and the text of
announcements. In tests and examples use `192.0.2.x`, `02:00:00:00:00:01` and
`someone@example.org`. GitHub looks for the obvious cases in every pull request. The same on your
PC, once you have committed:

```sh
python3 .github/private-data.py
```

The name and e-mail address in your commits become public too. GitHub can give you an address
that hides yours: Settings › Emails › Keep my email addresses private.

## Licence

clockd is [GPL-3.0-or-later](LICENSE). By sending a change you agree to publish it under that
licence.

- **Somebody else's code:** say where it comes from and under which licence. MIT, BSD, ISC,
  Apache-2.0, GPL-2.0-or-later and GPL-3.0 are fine. GPL-2.0-only (most Linux kernel drivers) and
  non-commercial licences don't fit.
- **Written with a language model (LLM):** fine, much of this project is. Say so in the pull
  request, and send only what you have confirmed yourself.

## What happens next

1. GitHub runs the checks. For people outside the project each run waits for approval first.
2. The change is read, tried on a clock and merged, sometimes with a small commit on top.
3. It ships with the next release and is credited in the changelog, the way you want it.

Release packages are built and signed by the maintainer.
