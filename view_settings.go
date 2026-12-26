package main

import (
	"github.com/egoist/mygo/ui"
)

func (l *launcher) settingsOverlay(c *ui.Context, t *ui.Theme) {
	ui.Overlay(c, func() {
		scrim := ui.RGBA(0, 0, 0, 0.55)
		if t.Dark {
			scrim = ui.RGBA(0, 0, 0, 0.65)
		}
		cardBg := t.Surface
		borderCol := t.Border
		if t.Dark {
			borderCol = ui.RGBA(255, 255, 255, 0.16)
		}

		closeOverlay := func() {
			l.showSettings = false
			l.settingsErr = ""
			l.focusInputIfMain(c)
		}

		save := func() {
			if err := l.applyShortcut(l.settingsShortcut); err != nil {
				l.settingsErr = err.Error()
				return
			}
			closeOverlay()
		}

		ui.Column(c).
			Fill().
			AlignItems(ui.Center).
			Justify(ui.Center).
			Background(scrim).
			Children(func() {
				card := ui.Column(c).
					Modal().
					Width(460).
					Padding(18, 20).
					Gap(12).
					Radius(12).
					Background(cardBg).
					Border(1, borderCol).
					Children(func() {
						ui.Row(c).AlignItems(ui.Center).Children(func() {
							ui.Text(c, "Global Shortcut").FontSize(15).TextColor(t.Text)
							ui.Spacer(c)
							closeBtn := ui.ButtonBase(c).
								Label("Close settings").
								Tooltip("Close (Esc)").
								Padding(3, 8).
								Radius(5).
								Border(1, t.Border).
								Background(t.Background).
								Children(func() {
									ui.Text(c, "Esc").FontSize(11).TextColor(t.TextMuted)
								})
							if closeBtn.Clicked() {
								closeOverlay()
							}
						})

						ui.Divider(c)

						ui.Text(c, "Current: "+l.shortcutStatus).
							FontSize(12).
							TextColor(t.TextMuted)

						ui.TextInput(c, &l.settingsShortcut).
							Bind(&l.settingsInput).
							Placeholder("e.g. Alt+Space, Cmd+Shift+Space (empty to disable)").
							FillWidth().
							AutoFocus().
							OnSubmit(save)

						ui.Row(c).Gap(6).Wrap().Children(func() {
							presets := []string{"Cmd+Shift+Space", "Alt+Space", "Ctrl+Alt+Space"}
							for _, p := range presets {
								label := p
								btn := ui.ButtonBase(c).
									Label("Use " + label).
									Padding(3, 8).
									Radius(5).
									Border(1, t.Border).
									Background(t.Background).
									Children(func() {
										ui.Text(c, label).FontSize(11).TextColor(t.Text)
									})
								if btn.Clicked() {
									l.settingsShortcut = label
									l.settingsErr = ""
									l.settingsInput.Focus(c)
								}
							}
							clearBtn := ui.ButtonBase(c).
								Label("Disable shortcut").
								Padding(3, 8).
								Radius(5).
								Border(1, t.Border).
								Background(t.Background).
								Children(func() {
									ui.Text(c, "Disable").FontSize(11).TextColor(t.TextMuted)
								})
							if clearBtn.Clicked() {
								l.settingsShortcut = ""
								l.settingsErr = ""
								l.settingsInput.Focus(c)
							}
						})

						if l.settingsErr != "" {
							ui.Text(c, l.settingsErr).
								FontSize(11).
								TextColor(ui.RGB(220, 76, 76))
						}

						ui.Divider(c)

						ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
							ui.Text(c, "Saved to settings.toml and applied immediately.").
								FontSize(11).
								TextColor(t.TextMuted).
								Grow(1).
								MinWidth(0)
							cancelBtn := ui.ButtonBase(c).
								Padding(5, 12).
								Radius(6).
								Border(1, t.Border).
								Background(t.Background).
								Children(func() {
									ui.Text(c, "Cancel").FontSize(12).TextColor(t.TextMuted)
								})
							if cancelBtn.Clicked() {
								closeOverlay()
							}
							saveBtn := ui.ButtonBase(c).
								Padding(5, 14).
								Radius(6).
								Background(ui.RGB(79, 124, 255)).
								Children(func() {
									ui.Text(c, "Save").FontSize(12).TextColor(ui.RGB(255, 255, 255))
								})
							if saveBtn.Clicked() {
								save()
							}
						})
					})
				if card.PressedOutside() || card.OverlayShortcut(0, ui.KeyEscape) || card.OverlayShortcut(ui.Cmd, ui.KeyComma) {
					closeOverlay()
				}
			})
	})
}
