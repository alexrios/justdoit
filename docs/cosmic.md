[← Back to README](../README.md)

# COSMIC Setup

COSMIC does not expose the XDG `GlobalShortcuts` portal (the Wayland desktop protocol apps use to register system-wide shortcuts), so the recommended setup runs `jdi` as a user `systemd` service with `--shortcut=""` (which disables built-in global shortcut registration) and binds a custom COSMIC shortcut to `jdi toggle`.

## 1. User `systemd` service

Save `~/.config/systemd/user/jdi.service`:

```ini
[Unit]
Description=Just Do it!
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

`%h/.local/bin/jdi` matches the install script default (`~/.local/bin/jdi`). If you installed with Homebrew (typically `/home/linuxbrew/.linuxbrew/bin/jdi`) or set `JDI_INSTALL_DIR`, replace `ExecStart` with the path printed by `command -v jdi`.

Enable and start it:

```bash
systemctl --user daemon-reload
systemctl --user enable --now jdi.service
```

Do not enable the tray's *Open at Login* option alongside `jdi.service`, as both start `jdi` at login and can race without `--shortcut=""`.

## 2. Custom shortcut

Add an entry to `~/.config/cosmic/com.system76.CosmicSettings.Shortcuts/v1/custom` (or via *Settings → Input Devices → Keyboard → View and customize shortcuts → Custom*):

```ron
{
    (modifiers: [Ctrl, Alt], key: "space"): Spawn("/home/<user>/.local/bin/jdi toggle"),
}
```

The file uses RON (Rusty Object Notation). If it already exists, merge the entry into the existing `{ ... }` map and preserve commas and existing shortcuts rather than overwriting the file.

Replace `<user>` with your literal username — COSMIC's `Spawn(...)` does not expand `~` or `systemd`'s `%h`. Homebrew or `JDI_INSTALL_DIR` users should substitute the full path printed by `command -v jdi` (for example `/home/linuxbrew/.linuxbrew/bin/jdi`).

## Verification & Troubleshooting

Check that the service is active and inspect recent logs:

```bash
systemctl --user status jdi.service
journalctl --user -u jdi.service -n 50
```

- If `jdi.service` is stopped when the shortcut runs, `jdi toggle` starts `jdi` visibly (with the default global shortcut enabled unless `shortcut = ""` is set in `settings.toml`) instead of staying hidden. Start `jdi.service` if you want it managed by `systemd` with `--shortcut=""`.
- If the new shortcut does not take effect immediately after editing the RON file, log out and back in or add it through COSMIC Settings.

## Auto-paste & Privacy

- Auto-paste requires writable `/dev/uinput` or one of `wtype`, `dotool`, or `ydotool` (checked in that order). Otherwise `jdi` shows `auto-paste: off` in the status bar, copies text to the clipboard, and sends a notification to paste manually.
- If a paste backend is detected but fails at runtime (for example, missing compositor support or `ydotoold` not running), `jdi` logs the error and shows an `Auto-paste failed` desktop notification reminding you to paste from the clipboard.
- When running as a `systemd` user service, **Run** command output is NOT written to the user journal (`journalctl --user -u jdi.service`) by default. Enable `--log-jobs-to-stderr` (or `log_jobs_to_stderr = true` in `settings.toml` / `JDI_LOG_JOBS_TO_STDERR=true`) only if you want job output mirrored to stderr. Local logs remain under `~/.config/jdi/logs/jobs/` (or `$XDG_CONFIG_HOME/jdi/logs/jobs/`), capped at 20 files of up to 2 MiB each with owner-only permissions. Avoid running commands that print secrets.
