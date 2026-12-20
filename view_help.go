package main

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

func (l *launcher) helpOverlay(c *ui.Context, t *ui.Theme) {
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

		ui.Column(c).
			Fill().
			AlignItems(ui.Center).
			Justify(ui.Center).
			Background(scrim).
			Children(func() {
				card := ui.Column(c).
					Modal().
					Width(580).
					Padding(18, 20).
					Gap(14).
					Radius(12).
					Background(cardBg).
					Border(1, borderCol).
					Children(func() {
						ui.Row(c).AlignItems(ui.Center).Children(func() {
							ui.Text(c, "Keyboard Shortcuts").FontSize(15).TextColor(t.Text)
							ui.Spacer(c)
							closeBtn := ui.ButtonBase(c).
								Label("Close shortcuts").
								Tooltip("Close (Esc / Ctrl+H)").
								Padding(3, 8).
								Radius(5).
								Border(1, t.Border).
								Background(t.Background).
								Children(func() {
									ui.Text(c, "Esc").FontSize(11).TextColor(t.TextMuted)
								})
							if closeBtn.Clicked() {
								l.showHelp = false
								if !l.editor.open && l.activeJobID == 0 {
									l.input.Focus(c)
								}
							}
						})

						ui.Divider(c)

						ui.Row(c).Gap(24).AlignItems(ui.Start).Children(func() {
							ui.Column(c).Grow(1).MinWidth(0).Gap(10).Children(func() {
								shortcutSection(c, t, "Navigation", [][2]string{
									{"↑ / ↓", "Move selection"},
									{"Ctrl+P / N", "Move selection"},
									{"Tab / Shift+Tab", "Cycle category"},
									{"Esc", "Clear query / close"},
									{"Ctrl+H", "Toggle this cheat sheet"},
								})
								shortcutSection(c, t, "Quick Prefixes (All mode)", [][2]string{
									{": / ; / s:", "Snippets"},
									{"> / p:", "Prompts"},
									{"w: / @", "Sites & search"},
									{"a:", "Installed apps"},
								})
							})
							ui.Column(c).Grow(1).MinWidth(0).Gap(10).Children(func() {
								shortcutSection(c, t, "Actions", [][2]string{
									{"↵", "Paste / Open / Resume job"},
									{shortcutText("Ctrl+↵"), "Run query as shell cmd"},
									{shortcutText("Ctrl+↵ (empty)"), "Copy selected value"},
									{shortcutText("Ctrl+N"), "New prompt"},
									{shortcutText("Ctrl+R"), "Reload files"},
								})
								shortcutSection(c, t, "Command Runner (fg)", [][2]string{
									{"Esc", "Send to background"},
									{"Ctrl+C", "Stop running job"},
									{shortcutText("Ctrl+↵"), "Copy output"},
								})
							})
						})

						ui.Divider(c)
						ui.Text(c, "Site search: type site name + term (e.g. github mygo) and press ↵.").
							FontSize(11).
							TextColor(t.TextMuted)
					})
				if card.PressedOutside() || card.OverlayShortcut(0, ui.KeyEscape) || card.OverlayShortcut(ui.Ctrl, ui.KeyH) {
					l.showHelp = false
					if !l.editor.open && l.activeJobID == 0 {
						l.input.Focus(c)
					}
				}
			})
	})
}

func shortcutSection(c *ui.Context, t *ui.Theme, title string, rows [][2]string) {
	ui.Column(c).Gap(6).FillWidth().Children(func() {
		ui.Text(c, strings.ToUpper(title)).
			FontSize(10).
			TextColor(t.TextMuted).
			LetterSpacing(0.6)
		for _, row := range rows {
			ui.Row(c).Gap(8).AlignItems(ui.Center).FillWidth().Children(func() {
				ui.Text(c, row[0]).
					FontSize(11).
					TextColor(t.Text).
					Background(t.Background).
					Border(1, t.Border).
					Padding(2, 6).
					Radius(4).
					Shrink(0)
				ui.Text(c, row[1]).
					FontSize(11).
					TextColor(t.TextMuted).
					SingleLine().
					Grow(1).
					MinWidth(0)
			})
		}
	})
}
