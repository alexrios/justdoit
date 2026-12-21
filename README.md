# Just Do it!

A desktop launcher for Linux and macOS (experimental).

![Just Do it! main window showing the All tab with Snippets, Prompts, Sites, Apps, and Run tabs, a live snippet preview pane, and the Ctrl+H Help footer](docs/screenshots/all.png)

## Features

- **Snippets:** keep recurring text items in `notes.txt` (`Label|Value`, copies and pastes `Value` only; plain lines copy verbatim; `#` comments are ignored) and paste them into the active text box. If auto-paste is unavailable, `jdi` copies to the clipboard and shows a notification to paste manually.
- **Prompts:** maintain a searchable library of reusable prompts in `prompts/` (top-level `.md` and `.txt` files; optional frontmatter `title`, `desc`/`description`, and `tags`, falling back to `# Heading` or the filename) with live preview and a built-in editor.
- **Sites & keyword search:** open bookmarks from `sites.txt` (`Label|URL|Description`, optional `Description`, or a plain `URL` line), including search templates (`%s` or `{query}`) triggered by typing `<site> <term>`.
- **Run:** run shell commands, move long-running ones to the background, switch back to them while `jdi` stays open, and save commands in `commands.json` (`id`, `title`, `command`, optional `description`). Commands run in your shell with your permissions, stop when canceled or when `jdi` quits, and do not survive restarts. Desktop notifications report status only (no command text or output). Up to 20 recent logs (capped on disk at 2 MiB each) remain local in `logs/jobs/` with owner-only permissions — avoid commands that print secrets.
- **Apps:** launch installed desktop applications.

| Prompts Library | Shortcut Cheat Sheet (`Ctrl+H`) |
| :---: | :---: |
| ![Prompts tab listing reusable prompts with tag pills, live preview, and Paste, Copy, and Edit buttons](docs/screenshots/prompts.png) | ![Keyboard Shortcuts overlay showing navigation keys, quick prefixes for snippets, prompts, sites, and apps, Enter to paste, open, or resume a job, Ctrl+Enter to run a query as a shell command or copy the selected value, and command runner controls](docs/screenshots/help.png) |

## Install

### Homebrew

```bash
brew tap alexrios/tap
brew install jdi
```

### Install script

```bash
curl -fsSL https://raw.githubusercontent.com/alexrios/justdoit/main/scripts/install.sh | sh
```

Installs to `~/.local/bin/jdi` (override with `JDI_INSTALL_DIR`) and verifies SHA-256 against the release's `checksums.txt`. Prebuilt binaries cover Linux `amd64`/`arm64` and macOS `arm64`/`amd64`. Releases are not cryptographically signed; download and inspect the script first if preferred.

On macOS (experimental), `jdi` ships as a standalone Go binary rather than a `.app` bundle:
- Auto-paste requires Accessibility permission in System Settings; without it, text is still copied to the clipboard.
- **Open at Login** and native notifications require a `.app` bundle with a bundle identifier and are unavailable in the standalone binary (use a LaunchAgent if you want autostart).

## Usage

Run `jdi` to start it in the background (or `jdi --show` to open the window immediately). Toggle the launcher with the default global shortcut `Ctrl+Alt+Space` (on macOS, `Alt` maps to `Option` — i.e. `⌃⌥Space`, and `Control+Option+Space` is also accepted).

Press `Ctrl+H` inside **Just Do it!** to open the keyboard shortcuts cheat sheet.

On the COSMIC desktop, see [docs/cosmic.md](docs/cosmic.md) to set up autostart and a custom shortcut.

### CLI commands

```bash
jdi toggle       # show or hide the launcher
jdi show         # show and focus
jdi hide         # hide
jdi new-prompt   # open directly in the prompt editor
jdi reload       # reload data files
jdi quit         # quit the app
jdi version      # print version and exit (works before or after flags; or use --version / -v)
```

`toggle`, `show`, `hide`, `new-prompt`, `reload`, and `quit` control an already-running `jdi` instance. When `jdi` is not running, `toggle`, `show`, and `new-prompt` start it visibly, while `hide`, `reload`, and `quit` exit with a message. `jdi version` works before or after flags (or use `--version` / `-v`).

## Configuration

Data and settings live in `~/.config/jdi/` on Linux (respects `$XDG_CONFIG_HOME` and uses the OS config directory on macOS, `~/Library/Application Support/jdi/`):

```text
~/.config/jdi/
├── settings.toml    # launcher settings and path overrides
├── notes.txt        # snippets
├── prompts/         # reusable prompt files (.md / .txt)
├── sites.txt        # bookmarks and search templates
├── commands.json    # saved commands
├── state.json       # local usage ranking
└── logs/jobs/       # local command logs (index.json and up to 20 .log files, 2 MiB max each, owner-only)
```

`state.json` and `logs/jobs/` stay in the default OS config directory even when `data_dir` is overridden. Missing `notes.txt`, `prompts/`, and `sites.txt` fall back to built-in samples, while `commands.json` starts empty.

See [examples/](examples/) for sample `settings.toml`, `notes.txt`, `sites.txt`, `commands.json`, and `prompts/code-review.md` files.

Values resolve in this order: **defaults < `settings.toml` < environment variables < CLI flags**.

| TOML key | Env var | CLI flag |
| :--- | :--- | :--- |
| — | `JDI_CONFIG` | `--config` |
| `data_dir` | `JDI_DATA_DIR` | `--data-dir` |
| `notes_file` | `JDI_FILE` | `--file` |
| `prompts_dir` | `JDI_PROMPTS_DIR` | `--prompts` |
| `sites_file` | `JDI_SITES_FILE` | `--sites` |
| `commands_file` | `JDI_COMMANDS_FILE` | `--commands` |
| `shortcut` | `JDI_SHORTCUT` | `--shortcut` |
| `hide_on_blur` | `JDI_HIDE_ON_BLUR` | `--hide-on-blur` |
| `log_jobs_to_stderr` | `JDI_LOG_JOBS_TO_STDERR` | `--log-jobs-to-stderr` |
| — | — | `--show` |
| — | — | `-v`, `--version` |

- `--shortcut=""`, `shortcut = ""` in `settings.toml`, or `JDI_SHORTCUT=""` disables global shortcut registration.
- Use `--hide-on-blur=false` to keep the window open when it loses focus.
- `--log-jobs-to-stderr` (off by default) mirrors command output from **Run** jobs to stderr.
- Run `jdi --help` for full flag descriptions and defaults.

## License

[AGPL-3.0-only](LICENSE)
