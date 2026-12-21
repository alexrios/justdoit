package main

import (
	"runtime"

	"github.com/egoist/mygo/ui"
)

func commandPlaceholderForOS(goos string) string {
	if goos == "darwin" {
		return `e.g. log stream --predicate 'process == "jdi"'`
	}
	return "e.g. journalctl --user -u jdi.service -f"
}

func (l *launcher) editorView(c *ui.Context, t *ui.Theme) {
	if c.Shortcut(0, ui.KeyEscape) {
		l.cancelEditor()
	}
	c.OnShortcut(ui.Cmd, ui.KeyEnter, l.saveEditor)

	heading := "New Prompt"
	if l.editor.editPath != "" {
		heading = "Edit Prompt"
	}

	bg := t.Background
	borderCol := t.Border
	if !c.Preferences().ReduceTransparency && !c.Vibrancy() {
		bg = t.Background.Alpha(0.78)
		if t.Dark {
			borderCol = ui.RGBA(255, 255, 255, 0.14)
		}
	}
	ui.Column(c).
		Fill().
		Padding(16, 18).
		Gap(10).
		Background(bg).
		Border(1, borderCol).
		Radius(14).
		Children(func() {
			ui.Row(c).AlignItems(ui.Center).Children(func() {
				ui.Text(c, heading).FontSize(16).TextColor(t.Text)
				ui.Spacer(c)
				ui.Text(c, shortcutText("Esc Cancel  Ctrl+↵ Save")).FontSize(11).TextColor(t.TextMuted)
			})
			ui.Divider(c)

			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, "Title").FontSize(11).TextColor(t.TextMuted)
				ui.TextInput(c, &l.editor.title).
					Bind(&l.editorTitle).
					FillWidth().
					Placeholder("e.g. Code Review (Concise)").
					Label("Prompt title")
			})

			ui.Row(c).Gap(10).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
					ui.Text(c, "Description (optional)").FontSize(11).TextColor(t.TextMuted)
					ui.TextInput(c, &l.editor.desc).
						FillWidth().
						Placeholder("Short subtitle shown in results").
						Label("Prompt description")
				})
				ui.Column(c).Width(220).Shrink(0).Gap(4).Children(func() {
					ui.Text(c, "Tags (comma-separated)").FontSize(11).TextColor(t.TextMuted)
					ui.TextInput(c, &l.editor.tags).
						FillWidth().
						Placeholder("code, review").
						Label("Prompt tags")
				})
			})

			ui.Column(c).Grow(1).MinHeight(0).Gap(4).Children(func() {
				ui.Text(c, "Prompt text").FontSize(11).TextColor(t.TextMuted)
				ui.TextArea(c, &l.editor.body).
					Grow(1).
					MinHeight(120).
					FillWidth().
					Placeholder("Write the reusable prompt text here…").
					Label("Prompt body")
			})

			if l.editor.errMsg != "" {
				ui.Text(c, l.editor.errMsg).FontSize(12).TextColor(t.Danger)
			}

			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Saved to: "+l.cfg.promptsDir).FontSize(11).TextColor(t.TextMuted).SingleLine().Grow(1).MinWidth(0)
				cancelBtn := ui.Button(c, "Cancel")
				if cancelBtn.Clicked() {
					l.cancelEditor()
				}
				saveBtn := ui.Button(c, "Save Prompt")
				if saveBtn.Clicked() {
					l.saveEditor()
				}
			})
		})
}

func (l *launcher) commandEditorView(c *ui.Context, t *ui.Theme) {
	if c.Shortcut(0, ui.KeyEscape) {
		l.cancelCmdEditor()
		return
	}
	c.OnShortcut(ui.Cmd, ui.KeyEnter, l.saveCmdEditor)

	heading := "Save Command"
	if l.cmdEditor.lineNum > 0 {
		heading = "Edit Saved Command"
	}

	bg := t.Background
	borderCol := t.Border
	if !c.Preferences().ReduceTransparency && !c.Vibrancy() {
		bg = t.Background.Alpha(0.78)
		if t.Dark {
			borderCol = ui.RGBA(255, 255, 255, 0.14)
		}
	}

	ui.Column(c).
		Fill().
		Padding(16, 18).
		Gap(10).
		Background(bg).
		Border(1, borderCol).
		Radius(14).
		Children(func() {
			ui.Row(c).AlignItems(ui.Center).Children(func() {
				ui.Text(c, heading).FontSize(16).TextColor(t.Text)
				ui.Spacer(c)
				ui.Text(c, shortcutText("Esc Cancel  Ctrl+↵ Save")).FontSize(11).TextColor(t.TextMuted)
			})
			ui.Divider(c)

			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, "Name").FontSize(11).TextColor(t.TextMuted)
				ui.TextInput(c, &l.cmdEditor.title).
					Bind(&l.cmdEditorTitle).
					FillWidth().
					Placeholder("e.g. Tail jdi logs").
					Label("Command name")
			})

			ui.Column(c).Gap(4).Children(func() {
				ui.Text(c, "Command").FontSize(11).TextColor(t.TextMuted)
				ui.TextInput(c, &l.cmdEditor.command).
					FillWidth().
					Placeholder(commandPlaceholderForOS(runtime.GOOS)).
					Label("Shell command")
			})

			ui.Column(c).Grow(1).MinHeight(0).Gap(4).Children(func() {
				ui.Text(c, "Description (what does this command do?)").FontSize(11).TextColor(t.TextMuted)
				ui.TextArea(c, &l.cmdEditor.desc).
					Grow(1).
					MinHeight(100).
					FillWidth().
					Placeholder("Describe when to use this command, flags, side effects…").
					Label("Command description")
			})

			if l.cmdEditor.errMsg != "" {
				ui.Text(c, l.cmdEditor.errMsg).FontSize(12).TextColor(t.Danger)
			}

			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Saved to: "+l.cfg.commandsPath).FontSize(11).TextColor(t.TextMuted).SingleLine().Grow(1).MinWidth(0)
				cancelBtn := ui.Button(c, "Cancel")
				if cancelBtn.Clicked() {
					l.cancelCmdEditor()
				}
				saveBtn := ui.Button(c, "Save Command")
				if saveBtn.Clicked() {
					l.saveCmdEditor()
				}
			})
		})
}
