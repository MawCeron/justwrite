<div align="center">

# justwrite

A terminal editor for prose. A black screen, one centered page, and a single line at the foot that tells you where you are.

[![CI](https://img.shields.io/github/actions/workflow/status/MawCeron/justwrite/ci.yml?branch=main&style=for-the-badge&label=CI)](https://github.com/MawCeron/justwrite/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/MawCeron/justwrite?style=for-the-badge)](https://github.com/MawCeron/justwrite/releases/latest)
[![License](https://img.shields.io/github/license/MawCeron/justwrite?style=for-the-badge)](https://github.com/MawCeron/justwrite/blob/main/LICENSE)
![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?style=for-the-badge&logo=go&logoColor=white)
![Bubble Tea](https://img.shields.io/badge/Bubble%20Tea-FF69B4?style=for-the-badge)

<img src="assets/justwrite.gif" alt="Typing two lines in justwrite, then naming and saving the file" width="100%">

<img src="assets/writing.svg" alt="A page of text centred in a wider terminal, with a status bar at the foot showing the filename and an unsaved marker" width="100%">

</div>

## What is this?

A text editor for writing prose, not code. There are no toolbars, no menus, no
line numbers and no frame around the page. The text sits centered and never
runs wider than 82 columns, because longer lines are hard to track back to.

Everything the editor knows about itself lives in a single line at the bottom:
the version, the document, and the way into the help. Every action is a keyboard
shortcut; you learn them once and they disappear.

It is one static binary with no cgo and no display server, so it runs anywhere
you can open a terminal, a headless writerdeck included.

## Install

Packages and binaries for Linux, macOS and Windows are on the
[releases page](https://github.com/MawCeron/justwrite/releases), for both x86-64
and ARM. Swap `amd64` for `arm64` below on a Raspberry Pi or an Apple Silicon
Mac.

Debian, Ubuntu:

```bash
sudo dpkg -i justwrite_*_linux_amd64.deb
```

Fedora, RHEL, openSUSE:

```bash
sudo rpm -i justwrite_*_linux_amd64.rpm
```

Anywhere else, unpack the archive and put the binary on your `$PATH`:

```bash
tar xzf justwrite_*_linux_amd64.tar.gz
sudo install justwrite /usr/local/bin/
```

With Go, from source:

```bash
go install github.com/MawCeron/justwrite@latest
```

Or from a clone:

```bash
git clone https://github.com/MawCeron/justwrite
cd justwrite
go build .
```

To build for a writing device you are not on, such as an ARM writerdeck:

```bash
GOOS=linux GOARCH=arm64 go build .
```

## Usage

```bash
justwrite              # a new document
justwrite draft.md     # open a file, or start one under that name
```

Naming a file that does not exist yet is how you start one: the name sticks, and
`Ctrl+S` saves straight to it.

## Keyboard shortcuts

| Shortcut | Action |
|---|---|
| `Ctrl+S` | Save |
| `Ctrl+O` | Open file |
| `Ctrl+N` | New document |
| `Ctrl+Q` | Quit |
| `Ctrl+Z` / `Ctrl+Y` | Undo / redo |
| `Ctrl+A` | Select all |
| `Ctrl+C` / `Ctrl+X` / `Ctrl+V` | Copy / cut / paste |
| `Ctrl+T` | Stats: words, characters, pages, read time |
| `Ctrl+F` | Find. `Enter`/`n` next match, `Shift+N` previous, `Tab` edits the query again, `Esc` closes |
| `F1` | Help |
| `?` | About, from inside the help. Anywhere else it types a `?` |
| `Ctrl+←/→` | Jump a word left or right |
| `Ctrl+W` | Delete the word before the cursor |
| `Shift+arrows` | Extend the selection |
| `Page Up/Down` | Scroll by page |
| `Shift+Page Up/Down` | Extend the selection |
| `Ctrl+Home/End` | Jump to the start or end of the document |
| `Ctrl+Shift+Home/End` | Extend the selection to the start or end |
| `Tab` | Insert 4 spaces |
| `Esc` | Close panel / cancel |

Undo works in bursts: one `Ctrl+Z` takes back a word, not a letter.

`F1` puts the whole list on screen, and `?` from there opens About. `←`/`→`
there cycle the theme, applying and saving it immediately:

![The help panel floating over the page, two columns of shortcuts](assets/help.svg)

`Ctrl+T` counts what you have written so far. `g` sets a goal for the
session, `d` for the whole document; either shows as `current / goal` once set:

![The stats panel showing words, characters, pages and read time](assets/stats.svg)

`Ctrl+F` finds text, case-insensitively and wrapping around the document:

![The find panel with a query typed in, over a page of text](assets/find.svg)

### In the file dialogs

| Shortcut | Action |
|---|---|
| type | Filter the listing |
| `Ctrl+H` | Show hidden and binary files |
| `Ctrl+R` | Ten most recently opened files (open dialog only) |
| `Tab` | Switch between the listing and the filename field |
| `Enter` | Enter a directory, or open the file |
| `Esc` | Clear the filter, then the recent list, then close |

![The open dialog listing a writing directory, directories first](assets/dialog.svg)

`Ctrl+R` swaps the listing for recently opened files, most recent first. It
helps when a draft and a journal live in folders nowhere near each other:

![The open dialog showing recently opened files instead of a directory](assets/dialog-recent.svg)

Binary files and dotfiles stay out of the listing by default. Stepping up to the
parent leaves the cursor on the directory you came out of.

Anything that would throw away unsaved work asks first: quitting, starting a
new document, opening another file, saving over an existing one. So does
quitting while a save is still being written.

![A confirmation panel asking whether to discard changes](assets/confirm.svg)

If the file changed on disk since it was opened (by another program, another
justwrite or a synced folder), `Ctrl+S` stops instead of overwriting it and
offers three ways out: reload the disk version, overwrite it anyway, or save as
a different file.

![A panel warning that the file changed on disk since it was opened, offering reload, overwrite, or save as](assets/conflict.svg)

## Themes

Three, cycled with `←`/`→` from the help panel (`F1`):

- `screen`, the default. Pure ANSI (0-15), so it takes on whatever colour
  scheme the terminal already has.
- `paper`: dark ink on a light page, with the background painted as well as
  the text.
  What makes justwrite usable on an e-ink writerdeck or in direct sunlight.
- `mono`: grayscale ANSI for a terminal with no truecolor, so nothing gets
  left to termenv's guesswork.

![The writing page under the paper theme: dark ink on a light background](assets/paper.svg)

![The writing page under the mono theme: grayscale text with a bright-white cursor](assets/mono.svg)

`NO_COLOR` wins over all three regardless.

## The status bar

| Shows | Means |
|---|---|
| *(nothing)* | A new document, untouched |
| `*` | A new document with changes. There is no name yet, so it does not invent one |
| `draft.md` | Saved, and matching what is on disk |
| `draft.md*` | Edited since the last save |
| `saved` | Written to disk just now |
| `still saving` | `Ctrl+S` again before the last save finished; it is not started twice |
| a message in red | Something went wrong, and why: a save or an autosave failed, or another justwrite has the document open. It stays until the next message |

## Details worth knowing

### Saving is atomic

Writes go to a temporary file beside the document and are renamed into place, so
an interrupted or failed save leaves the previous draft intact.

### Unsaved changes survive a crash

Once you pause typing for two seconds, or every thirty while you never do,
justwrite writes a hidden `.name.jw.swp` file beside the document, with the same
atomic write a real save uses. It writes only when something changed since the
last copy, which spares the SD card or eMMC of a writerdeck. A clean save or a
clean quit removes it; if it is ever still there and differs from the document
the next time it opens, justwrite offers to recover it: `y` recovers it, `n` or
`Esc` leaves it for later, and only `d` deletes it. A document that has no name
yet autosaves into justwrite's config directory instead, and starting justwrite
without a file after a crash offers it back and asks for a name.

### One document, one justwrite

If another justwrite already has the document open, the status bar says so. That
second copy keeps no autosave of its own, so it never overwrites or deletes the
first one's.

### A slow disk never freezes the page

Saving, opening, reloading and listing a directory happen in the background, so
a network share or a USB stick that stops answering does not take the editor
with it. Text you type while a save is running stays marked as unsaved, with its
own autosave.

### Saving follows symlinks

A document opened through a link is written to what the link points at, and the
link stays.

### Only UTF-8 files open

Anything else, such as Latin-1 or Windows-1252, is refused with the reason
instead of being rewritten with replacement characters on the next save.

### Line endings are preserved

A file that uses CRLF keeps using CRLF; everything else is saved as LF. A file
that mixes both is saved as CRLF.

### The clipboard travels

Copying works over SSH and inside tmux, with no display server. For tmux, add
`set -g set-clipboard on`. Text pasted in from elsewhere lands as a single undo
step.

### Colours are optional

`NO_COLOR` is honoured, and the layout carries the meaning on its own.

### Settings live in a config file

There are no environment variables. The stats panel's session and document
goals, and the active theme, are kept at the OS's usual config location (e.g.
`~/.config/justwrite/config` on Linux) and written only from inside the app, so
there is nothing to edit by hand.

### Reopening a document remembers where you left it

The cursor position for every file justwrite has opened lives in a separate
state file next to config, capped at the 50 most recent. Both files are private
to you (`0600`) and written atomically, like a document.

## Project structure

```
justwrite/
├── assets/        README screens, and the scripts that generate them
├── internal/
│   ├── editor/    the document: buffer, selection, undo, wrapping, files
│   └── ui/        Bubble Tea model, status bar, overlays, file dialogs
├── CHANGELOG.md
├── CONTRIBUTING.md
├── LICENSE
├── README.md
├── go.mod
├── go.sum
└── main.go
```

`internal/editor` does not import Bubble Tea; it is the document on its own,
and most of the tests live there.

## Contributing

Issues and pull requests are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) covers
building, testing and how branches and commits are kept, and
[CHANGELOG.md](CHANGELOG.md) lists what has actually shipped.

The screens above are generated: `./assets/screens.sh` renders the editor's
real `View()` output to SVG, so they stay in step with the interface. The demo
at the top is a real recording; `assets/tapes/` has the scripts behind it.

## License

[MIT](LICENSE) © 2026 Mauricio Cerón
