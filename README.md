# Just Do it!

A fast desktop launcher for Linux and macOS (experimental).

![Just Do it! launcher](docs/screenshots/all.png)

## Features

- **Snippets:** keep recurring text items in `notes.txt` (`Label|Value`) and paste them into the active text box.
- **Prompts:** maintain a searchable library of reusable prompts in `prompts/` with live preview and a built-in editor.
- **Sites & instant search:** open bookmarks from `sites.txt` (`Label|URL|Description`), including search templates (`%s` or `{query}`).
- **Commands:** run shell commands, send long-running ones to the background, resume them anytime, and bookmark useful commands with descriptions in `commands.json`.
- **Apps:** launch installed desktop applications.

| Prompts Library | Shortcut Cheat Sheet (`Ctrl+H`) |
| :---: | :---: |
| ![Prompts](docs/screenshots/prompts.png) | ![Shortcuts](docs/screenshots/help.png) |

## Install

### Homebrew

```bash
brew tap alexrios/tap
brew install jdi
```

### Install script

```bash
curl -fsSL https://raw.githubusercontent.com/alexrios/jdi/main/scripts/install.sh | sh
```

### COSMIC

If you are using COSMIC, see [docs/cosmic.md](docs/cosmic.md).

## Usage

Press `Ctrl+H` inside **Just Do it!** to open the keyboard shortcuts cheat sheet.

### CLI commands

```bash
jdi toggle       # show or hide the launcher
jdi show         # show and focus
jdi hide         # hide
jdi new-prompt   # open directly in the prompt editor
jdi reload       # reload data files
jdi version      # print version and exit
jdi quit         # quit the app
```

## Configuration

Data and settings live in `~/.config/jdi/` by default:

```text
~/.config/jdi/
├── settings.toml
├── notes.txt
├── prompts/
├── sites.txt
└── commands.json
```

See [examples/](examples/) for sample files.

Values resolve in this order: **defaults < `settings.toml` < environment variables < CLI flags**.

```toml
[general]
shortcut = "Ctrl+Alt+Space"
hide_on_blur = true

[paths]
data_dir = "~/.config/jdi"
# notes_file = "~/notes/snippets.txt"
# prompts_dir = "~/notes/prompts"
# sites_file = "~/notes/sites.txt"
# commands_file = "~/notes/commands.json"
```

Environment variables: `JDI_CONFIG`, `JDI_DATA_DIR`, `JDI_FILE`, `JDI_PROMPTS_DIR`, `JDI_SITES_FILE`, `JDI_COMMANDS_FILE`, `JDI_SHORTCUT`, `JDI_HIDE_ON_BLUR`.

CLI flags: `--config`, `--data-dir`, `--file`, `--prompts`, `--sites`, `--commands`, `--shortcut`, `--hide-on-blur`, `--show`, `--version`.

## License

[AGPL-3.0](LICENSE)
