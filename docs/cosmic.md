# COSMIC Setup

COSMIC does not expose the XDG `GlobalShortcuts` portal, so the recommended setup runs `jdi` as a user `systemd` service with `--shortcut=""` and binds a custom COSMIC shortcut to `jdi toggle`.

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

Enable and start it:

```bash
systemctl --user daemon-reload
systemctl --user enable --now jdi.service
```

## 2. Custom shortcut

Add an entry to `~/.config/cosmic/com.system76.CosmicSettings.Shortcuts/v1/custom` (or via *Settings → Input Devices → Keyboard → View and customize shortcuts → Custom*):

```ron
{
    (modifiers: [Ctrl, Alt], key: "space"): Spawn("/home/<user>/.local/bin/jdi toggle"),
}
```
