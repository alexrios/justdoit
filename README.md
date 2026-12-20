# Just Do it!

A fast, resident desktop launcher written in pure Go with [MyGo](https://mygo.run) (`mygo/ui`, native GPU rendering, `CGO_ENABLED=0`). Runs on **Linux (COSMIC / Wayland, X11)** and **macOS**.

The CLI binary and configuration directory are named **`jdi`**.

![Just Do it! launcher](docs/screenshots/all.png)

## Features

- **Snippets (`zmenu`-compatible):** reads `notes.txt` (`Label|Value` per line, copying only `Value`; plain lines copy the whole line).
- **Reusable prompts:** reads `.md`/`.txt` files from `prompts/` (optional frontmatter `title`, `desc`, `tags`, or first `# Heading`), searches both titles and prompt bodies (title ranked higher), includes a live preview pane and a built-in editor (`Ctrl+N` / `⌘N`).
- **Auto-paste into active text boxes:** copies to clipboard and hides the panel so focus returns to the previous window, then sends `Ctrl+V` / `Cmd+V`:
  - **Linux:** embedded pure-Go `/dev/uinput` virtual keyboard (zero external dependencies when `/dev/uinput` is writable), with fallback to `wtype`, `dotool`, or `ydotool`.
  - **macOS:** `osascript` via System Events (requires Accessibility permission once in System Settings).
- **Sites & instant search templates:** reads `sites.txt` (`Label|URL|Description`). URLs with `%s` or `{query}` become instant search sites — type `github mygo` and press `Enter` to open `https://github.com/search?q=mygo`.
- **Command runner (bg/fg) & saved bookmarks:** type any command and press `Ctrl+Enter` (`⌘↵` on macOS) — no prefix needed. If the query starts with a valid `jdi` prefix (`:`, `>`, `w:`, `a:`), it warns `Not a runnable command` instead of executing. Press `Esc` to keep a slow command running in the background; select it later in `Run` (or `All`) and press `Enter` to resume foreground output. Logs persist in `~/.config/jdi/logs/jobs/` with `index.json` history and tee to `stderr` / `journald`. Click **Save** to bookmark a command in `commands.txt` with a name and description.
- **Installed apps:** asynchronous discovery (`mygo.Shell.InstalledApps`) with lazy icon caching.
- **Shortcut cheat sheet:** press `Ctrl+H` anywhere for a modal overlay of all shortcuts and prefixes.

| Prompts Library | Shortcut Cheat Sheet (`Ctrl+H`) |
| :---: | :---: |
| ![Prompts](docs/screenshots/prompts.png) | ![Shortcuts](docs/screenshots/help.png) |

## Install & Build

Requires Go (`go.mod` specifies the version) and optionally [`mise`](https://mise.jdx.dev):

```bash
# With mise
mise run build      # builds bin/jdi (CGO_ENABLED=0)
mise run test       # runs unit and ui.Tester checks
mise run vet        # runs go vet and mygo vet
mise run run        # builds and shows immediately

# Or with Go directly
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=v0.1.0" -o bin/jdi .
```

To install for daily use:

```bash
install -Dm755 bin/jdi ~/.local/bin/jdi
```

## Configuration

By default, **Just Do it!** stores its data and logs under `~/.config/jdi/` (or `$XDG_CONFIG_HOME/jdi/`):

```text
~/.config/jdi/
├── settings.toml   # general configuration
├── notes.txt       # snippets (Label|Value)
├── prompts/        # reusable prompts (.md / .txt)
├── sites.txt       # bookmarks & search templates (Label|URL|Description)
├── commands.txt    # saved command bookmarks (Label|Command|Description)
└── logs/jobs/      # persistent job logs + index.json
```

See [examples/](examples/) for sample files.

### Precedence

**Defaults (`~/.config/jdi/`) < `settings.toml` < Environment Variables < CLI Flags**

#### `settings.toml`

```toml
[general]
shortcut = "Ctrl+Alt+Space"
hide_on_blur = true

[paths]
data_dir = "~/.config/jdi"
# Optional per-file overrides:
# notes_file = "~/Sync/notes.txt"
# prompts_dir = "~/Sync/prompts"
# sites_file = "~/Sync/sites.txt"
# commands_file = "~/Sync/commands.txt"
```

#### Environment variables

- `JDI_CONFIG` — path to `settings.toml`
- `JDI_DATA_DIR` — base data directory
- `JDI_FILE` — snippets file path
- `JDI_PROMPTS_DIR` — prompts directory path
- `JDI_SITES_FILE` — sites file path
- `JDI_COMMANDS_FILE` — saved commands file path
- `JDI_SHORTCUT` — global shortcut (empty to disable)
- `JDI_HIDE_ON_BLUR` — `true` / `false`

#### CLI flags

- `--config`, `--data-dir`, `--file`, `--prompts`, `--sites`, `--commands`
- `--shortcut` (default `Ctrl+Alt+Space`; pass `""` to bind externally)
- `--hide-on-blur=true|false`
- `--show` — open the window immediately on startup
- `--version` / `-v` — print version and exit

## CLI Commands (single-instance)

```bash
jdi toggle       # show/hide running instance
jdi show         # show and focus
jdi hide         # hide
jdi new-prompt   # open directly in the prompt editor
jdi reload       # reload notes, prompts, sites, and commands
jdi version      # print version and exit
jdi quit         # quit the daemon
```

## Keyboard Shortcuts

- `↑` / `↓` or `Ctrl+P` / `Ctrl+N`: navigate
- `Tab` / `Shift+Tab`: cycle modes (`All`, `Snippets`, `Prompts`, `Sites`, `Apps`, `Run`)
- Quick prefixes in `All` mode: `:` / `;` / `s:` snippet, `>` / `p:` prompt, `w:` / `@` site, `a:` app
- `Enter`: paste / open site / launch app / resume job in foreground
- `Ctrl+Enter` (`⌘↵` on macOS): run query as shell command (warns if a valid prefix is present); copies selected value when query is empty
- `Ctrl+N` (`⌘N`): new prompt
- `Ctrl+R` (`⌘R`): reload files
- `Ctrl+H`: toggle shortcut cheat sheet
- `Esc`: clear search / close overlay / send running job to background / hide window

## COSMIC / Wayland Setup

COSMIC does not expose the XDG `GlobalShortcuts` portal, so the recommended setup runs `jdi` as a `systemd --user` service with `--shortcut=""` and binds a custom COSMIC shortcut to `jdi toggle`.

### 1. User systemd unit (`~/.config/systemd/user/jdi.service`)

```ini
[Unit]
Description=Just Do it! (jdi) resident launcher
PartOf=graphical-session.target
After=graphical-session.target

[Service]
Type=simple
ExecStart=%h/.local/bin/jdi --shortcut=""
Restart=on-failure
RestartSec=2

[Install]
WantedBy=graphical-session.target
```

```bash
systemctl --user daemon-reload
systemctl --user enable --now jdi.service
journalctl --user -u jdi.service -f
```

### 2. Custom COSMIC shortcut

Add to `~/.config/cosmic/com.system76.CosmicSettings.Shortcuts/v1/custom` (or via *Settings → Input Devices → Keyboard → View and customize shortcuts → Custom*):

```ron
{
    (modifiers: [Ctrl, Alt], key: "space"): Spawn("/home/<user>/.local/bin/jdi toggle"),
}
```

### 3. Auto-paste (`/dev/uinput`)

On Linux, **Just Do it!** uses an embedded `/dev/uinput` virtual keyboard to send `Ctrl+V` after hiding. Ensure your user has write permission (`test -w /dev/uinput`); otherwise it falls back to `wtype`, `dotool`, `ydotool`, or copy-only.

## macOS Notes

- Builds natively with `CGO_ENABLED=0`; package as a `.app` bundle with `go tool mygo build` so `LSUIElement: true` from [mygo.json](mygo.json) is applied.
- Real Liquid Glass vibrancy is enabled automatically on macOS.
- Use the **Open at Login** tray menu checkbox instead of systemd.
- Grant Accessibility permission once (`System Settings → Privacy & Security → Accessibility`) for `osascript` auto-paste.

## License

[AGPL-3.0](LICENSE)
