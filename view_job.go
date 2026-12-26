package main

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
)

func jobStatusColors(t *ui.Theme, s jobStatus) (bg, fg ui.Color) {
	if t.Dark {
		switch s {
		case jobRunning:
			return ui.RGBA(125, 211, 252, 0.16), ui.Hex("#7DD3FC")
		case jobDone:
			return ui.RGBA(134, 239, 172, 0.15), ui.Hex("#86EFAC")
		case jobFailed:
			return ui.RGBA(252, 165, 165, 0.16), ui.Hex("#FCA5A5")
		case jobCanceled:
			return ui.RGBA(245, 199, 126, 0.14), ui.Hex("#F5C77E")
		}
	} else {
		switch s {
		case jobRunning:
			return ui.RGBA(2, 132, 199, 0.12), ui.Hex("#0369A1")
		case jobDone:
			return ui.RGBA(22, 163, 74, 0.12), ui.Hex("#166534")
		case jobFailed:
			return ui.RGBA(220, 38, 38, 0.12), ui.Hex("#991B1B")
		case jobCanceled:
			return ui.RGBA(217, 119, 6, 0.12), ui.Hex("#9A5B00")
		}
	}
	return t.Surface, t.TextMuted
}

func (l *launcher) sendJobToBackground() {
	l.setActiveJobID(0)
	l.modeIdx = int(modeRun)
	l.rebuildAll()
	l.applyFilter()
	l.input.Focus()
}

func (l *launcher) jobView(c *ui.Context, t *ui.Theme) {
	var (
		knownGen  uint64
		cachedOut string
	)
	if l.lastJobID == l.activeJobID {
		knownGen = l.lastJobGen
		cachedOut = l.lastJobOut
	}
	snap, gen, ok := l.jobs.getIfChanged(l.activeJobID, knownGen, cachedOut)
	if !ok {
		l.lastJobID, l.lastJobGen, l.lastJobOut = 0, 0, ""
		l.sendJobToBackground()
		return
	}
	l.lastJobID, l.lastJobGen, l.lastJobOut = snap.ID, gen, snap.Output

	if c.Shortcut(0, ui.KeyEscape) {
		l.sendJobToBackground()
		return
	}
	if snap.Status == jobRunning && c.Shortcut(ui.Ctrl, ui.KeyC) {
		l.jobs.cancel(snap.ID)
	}
	if c.Shortcut(ui.Cmd, ui.KeyEnter) && snap.Output != "" {
		if l.onCopy != nil {
			l.onCopy(snap.Output)
		}
		l.statusMsg = "Copied output"
	}

	if snap.Status == jobRunning && !c.WindowHidden() {
		c.After(250 * time.Millisecond)
	}

	bg, borderCol := modalPanelColors(c, t)

	badgeBg, badgeFg := jobStatusColors(t, snap.Status)
	statusLabel := snap.Status.label()
	if snap.Status == jobFailed {
		statusLabel = fmt.Sprintf("Exit %d", snap.ExitCode)
	}
	elapsed := snap.elapsed(time.Now()).Truncate(100 * time.Millisecond).String()

	ui.Column(c).
		Fill().
		Padding(16, 18).
		Gap(10).
		Background(bg).
		Border(1, borderCol).
		Radius(14).
		Children(func() {
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconTerminal).FontSize(16).TextColor(badgeFg).Shrink(0)
				cmdEl := ui.Text(c, snap.Command).FontSize(14).TextColor(t.Text).SingleLine().Grow(1).MinWidth(0)
				if cmdEl.Truncated() {
					cmdEl.Tooltip(snap.Command)
				}
				ui.Text(c, elapsed).FontSize(11).TextColor(t.TextMuted).FontFeatures("tnum").Shrink(0)
				ui.Text(c, statusLabel).
					FontSize(10).
					TextColor(badgeFg).
					Background(badgeBg).
					Padding(2, 7).
					Radius(4).
					Shrink(0)
			})

			ui.Divider(c)

			outText := snap.Output
			if outText == "" {
				if snap.Status == jobRunning {
					outText = "Running…"
				} else {
					outText = "(no output)"
				}
			}
			ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
				ui.Text(c, outText).
					FontSize(12).
					LineHeight(1.45).
					TextColor(t.Text).
					Selectable().
					FillWidth()
			})

			if snap.Truncated {
				ui.Text(c, "Output truncated to last 256 KB. Full log: "+snap.LogPath).
					FontSize(10).TextColor(t.TextMuted).Selectable().SingleLine()
			} else if snap.LogPath != "" {
				ui.Text(c, "Log: "+snap.LogPath).
					FontSize(10).TextColor(t.TextMuted).Selectable().SingleLine()
			}

			ui.Divider(c)

			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				hint := shortcutText("Esc Background  Ctrl+↵ Copy")
				if snap.Status == jobRunning {
					hint = shortcutText("Esc Background  Ctrl+C Stop  Ctrl+↵ Copy")
				}
				ui.Text(c, hint).FontSize(11).TextColor(t.TextMuted).Grow(1).MinWidth(0).SingleLine()

				if snap.Output != "" {
					copyBtn := ui.Button(c, "Copy Output")
					if copyBtn.Clicked() {
						if l.onCopy != nil {
							l.onCopy(snap.Output)
						}
						l.statusMsg = "Copied output"
					}
				}
				saveBtn := ui.Button(c, "Save")
				if saveBtn.Clicked() {
					l.openSaveCommand(snap.Command, snap.ID)
				}

				if snap.Status == jobRunning {
					stopBtn := ui.Button(c, "Stop")
					if stopBtn.Clicked() {
						l.jobs.cancel(snap.ID)
					}
					bgBtn := ui.Button(c, "Background")
					if bgBtn.Clicked() {
						l.sendJobToBackground()
					}
				} else {
					delBtn := ui.Button(c, "Remove")
					if delBtn.Clicked() {
						l.jobs.remove(snap.ID)
						l.sendJobToBackground()
					}
					rerunBtn := ui.Button(c, "Rerun")
					if rerunBtn.Clicked() {
						newID := l.jobs.start(snap.Command)
						if newID > 0 {
							l.setActiveJobID(newID)
						}
					}
					backBtn := ui.Button(c, "Back")
					if backBtn.Clicked() {
						l.sendJobToBackground()
					}
				}
			})
		})
}
