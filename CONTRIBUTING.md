# Contributing to justwrite

Issues and pull requests are welcome. justwrite is a personal project, so a
change that alters how the editor feels for everyone (a new mode, a format it
renders, a default it changes) is best opened as an issue first, to talk it
through before any code is written.

## Building and testing

You need Go 1.26 or later. There is no cgo and nothing else to install.

```bash
go build .
go vet ./...
go test ./...
go test -race ./...   # needs cgo; CI runs it on Linux
```

CI runs the same commands on Linux and Windows for every push and pull
request. A change that touches files or paths should also pass
`GOOS=windows go vet ./...`.

`internal/editor` is the document on its own and does not import Bubble Tea.
Most of the tests live there. `internal/ui` is the interface around it.

## Branches

- `develop` is where work lands. Open pull requests against it.
- `main` only moves at a release, and always as a fast-forward of `develop`.
- Merges are fast-forward only: the history has no merge commits. Rebase your
  branch on `develop` rather than merging `develop` into it.

## Commits

- One logical change per commit. An issue can take several commits; put
  `Fixes #N` on the last one.
- Every commit builds and passes the tests on its own.
- The message is a short subject in the imperative (`fix: keep the cursor on
  screen after a paste`), then a body that says what changed and why, not
  how the code does it.
- A bug fix comes with a test that fails without it.

## Screens and demo

The stills in the README are the editor's real `View()` rendered to SVG.
Regenerate them after any change to the interface:

```bash
go install github.com/wader/ansisvg@latest
./assets/screens.sh
```

The GIF at the top is recorded with VHS; see
[assets/tapes/README.md](assets/tapes/README.md).

## Changelog

[CHANGELOG.md](CHANGELOG.md) is written when a release is cut, from the
commits that went into it, so a pull request does not need to touch it.
