package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	winWidth    = 820
	winHeight   = 560
	rowIconSize = 22
	defaultBind = "Ctrl+Alt+Space"
)

type config struct {
	dataDir      string
	notesPath    string
	promptsDir   string
	sitesPath    string
	commandsPath string
	shortcut     string
	showOnBoot   bool
	hideOnBlur   bool
}

type commandEditorState struct {
	open        bool
	lineNum     int // 0 for new bookmark, 1-based for edit
	title       string
	command     string
	desc        string
	errMsg      string
	returnJobID int
}

type promptEditorState struct {
	open     bool
	editPath string // empty for new prompt
	title    string
	desc     string
	tags     string
	body     string
	errMsg   string
}

type launcher struct {
	cfg            config
	win            *mygo.Window
	tray           *mygo.Tray
	quitting       bool
	paste          pasteBackend
	shortcutStatus string

	snippets       []entry
	prompts        []entry
	sites          []entry
	commands       []entry
	apps           []entry
	allEntries     []entry
	snippetsSource string
	promptsSource  string
	sitesSource    string
	commandsSource string
	loadingApps    bool
	icons          map[string]*ui.Bitmap

	jobs           *jobManager
	activeJobID    int
	showHelp       bool
	cmdEditor      commandEditorState
	cmdEditorTitle ui.Handle

	mode          viewMode
	modeIdx       int
	effectiveMode viewMode
	query         string
	filtered      []entry
	chosen        int
	list          ui.ListState
	input         ui.Handle
	editorTitle   ui.Handle
	editor        promptEditorState

	statusMsg string

	// Testable side-effect hooks (default to real MyGo/OS operations).
	onCopy    func(text string)
	onPaste   func(text string)
	onOpenURL func(url string)
	onHide    func()
	onLaunch  func(app mygo.InstalledApp)
	onConfirm func(title, detail string) bool
}

func newLauncher(cfg config) *launcher {
	l := &launcher{
		cfg:   cfg,
		paste: detectPasteBackend(),
		icons: map[string]*ui.Bitmap{},
		jobs:  newJobManagerWithDir(defaultJobsLogDir(), os.Stderr),
	}
	l.list.Selected = &l.chosen
	l.jobs.onUpdate = func() {
		if l.win != nil {
			l.win.Update(func() {
				l.rebuildAll()
				l.applyFilter()
			})
		}
	}
	l.jobs.onFinish = func(snap jobSnapshot) {
		hidden := l.win == nil || !l.win.IsVisible()
		if hidden || l.activeJobID != snap.ID {
			title := fmt.Sprintf("Command %s", strings.ToLower(snap.Status.label()))
			if snap.Status == jobFailed {
				title = fmt.Sprintf("Command failed (exit %d)", snap.ExitCode)
			}
			body := snap.Command
			if snap.LastLine != "" {
				body = snap.LastLine
			}
			mygo.NewNotification(mygo.NotificationOptions{
				ID:     fmt.Sprintf("jdi-job-%d", snap.ID),
				Title:  title,
				Body:   body,
				Silent: true,
			}).Show()
		}
	}
	l.onCopy = func(text string) {
		mygo.Clipboard.WriteText(text)
	}
	l.onPaste = func(text string) {
		mygo.Clipboard.WriteText(text)
		if l.paste.available() {
			go func() {
				if err := l.paste.sendPaste(); err != nil {
					log.Printf("auto-paste failed (%s): %v", l.paste.name, err)
				}
			}()
		} else {
			mygo.NewNotification(mygo.NotificationOptions{
				ID:     "jdi-clipboard",
				Title:  "Copied to clipboard",
				Body:   shortcutText("Press Ctrl+V to paste."),
				Silent: true,
			}).Show()
		}
	}
	l.onOpenURL = func(url string) {
		if err := mygo.Shell.OpenExternal(url); err != nil {
			log.Printf("opening %s: %v", url, err)
		}
	}
	l.onHide = l.hide
	l.onLaunch = func(app mygo.InstalledApp) {
		if err := mygo.Shell.LaunchApp(app); err != nil {
			log.Printf("launching %s: %v", app.Name, err)
		}
	}
	l.onConfirm = func(title, detail string) bool {
		res, err := mygo.Dialog.Message(mygo.MessageOptions{
			Parent:             l.win,
			Type:               mygo.MessageWarning,
			Title:              title,
			Message:            title,
			Detail:             detail,
			Buttons:            []string{"Delete", "Cancel"},
			DefaultButton:      1,
			CancelButton:       1,
			DestructiveButtons: []int{0},
		})
		return err == nil && res.Button == 0
	}

	l.reloadFiles()
	return l
}

func (l *launcher) reloadFiles() {
	l.snippets, l.snippetsSource = loadSnippets(l.cfg.notesPath)
	l.prompts, l.promptsSource = loadPrompts(l.cfg.promptsDir)
	l.sites, l.sitesSource = loadSites(l.cfg.sitesPath)
	l.commands, l.commandsSource = loadCommands(l.cfg.commandsPath)
	l.rebuildAll()
	l.applyFilter()
}

func (l *launcher) rebuildAll() {
	jobSnaps := l.jobs.list()
	now := time.Now()
	total := len(jobSnaps) + len(l.commands) + len(l.snippets) + len(l.prompts) + len(l.sites) + len(l.apps)
	all := make([]entry, 0, total)
	for _, j := range jobSnaps {
		e := entry{
			Kind:      kindJob,
			ID:        fmt.Sprintf("job:%d", j.ID),
			Title:     j.Command,
			Detail:    j.detail(now),
			Value:     j.Output,
			Source:    j.Status.label(),
			JobID:     j.ID,
			JobStatus: j.Status,
		}
		e.index()
		all = append(all, e)
	}
	all = append(all, l.commands...)
	all = append(all, l.snippets...)
	all = append(all, l.prompts...)
	all = append(all, l.sites...)
	all = append(all, l.apps...)
	l.allEntries = all
}

func (l *launcher) applyFilter() {
	l.mode = viewMode(l.modeIdx)
	l.filtered, l.effectiveMode = filterEntries(l.allEntries, l.mode, l.query)
	l.clampSelection()
}

func (l *launcher) clampSelection() {
	if len(l.filtered) == 0 {
		l.list.Choose(-1)
		return
	}
	idx := min(max(l.chosen, 0), len(l.filtered)-1)
	l.list.Choose(idx)
}

func (l *launcher) choose(i int) {
	if len(l.filtered) == 0 {
		l.list.Choose(-1)
		return
	}
	n := len(l.filtered)
	idx := (i%n + n) % n
	l.list.Choose(idx)
	l.list.ScrollIntoView(idx)
}

func (l *launcher) selectedEntry() (entry, bool) {
	if len(l.filtered) == 0 || l.chosen < 0 || l.chosen >= len(l.filtered) {
		return entry{}, false
	}
	return l.filtered[l.chosen], true
}

func (l *launcher) cycleMode(delta int) {
	n := len(modeLabels)
	l.modeIdx = (l.modeIdx + delta + n) % n
	l.applyFilter()
	if len(l.filtered) > 0 {
		l.list.Choose(0)
		l.list.ScrollTo(0, ui.Start)
	}
}

func (l *launcher) loadAppsAsync() {
	if l.win == nil || l.loadingApps {
		return
	}
	l.loadingApps = true
	go func() {
		apps, err := mygo.Shell.InstalledApps()
		if err != nil {
			log.Printf("installed apps: %v", err)
		}
		entries := make([]entry, 0, len(apps))
		for _, app := range apps {
			entries = append(entries, appToEntry(app))
		}
		l.win.Update(func() {
			l.apps = entries
			l.loadingApps = false
			l.rebuildAll()
			l.applyFilter()
		})
	}()
}

func (l *launcher) runCommand(cmd string) {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return
	}
	id := l.jobs.start(cmd)
	if id > 0 {
		l.query = ""
		l.rebuildAll()
		l.applyFilter()
		l.activeJobID = id
	}
}

func (l *launcher) handleCtrlEnter() {
	q := strings.TrimSpace(l.query)
	if q == "" {
		l.activate(false)
		return
	}
	// Ignore Ctrl+Enter when query starts with a valid jdi prefix to avoid running invalid commands.
	if hasModePrefix(q) {
		l.statusMsg = "Not a runnable command (remove prefix first)"
		return
	}
	l.runCommand(q)
}

func (l *launcher) activate(autoPaste bool) {
	e, ok := l.selectedEntry()
	if !ok {
		return
	}
	switch e.Kind {
	case kindApp:
		if l.onHide != nil {
			l.onHide()
		}
		if e.App != nil && l.onLaunch != nil {
			l.onLaunch(*e.App)
		}
	case kindSite:
		targetURL := resolveSiteURL(e.Value, e.SearchQuery)
		if autoPaste {
			l.statusMsg = "Opening: " + e.Title
			if l.onHide != nil {
				l.onHide()
			}
			if l.onOpenURL != nil {
				l.onOpenURL(targetURL)
			}
		} else {
			l.statusMsg = "Copied URL: " + e.Title
			if l.onCopy != nil {
				l.onCopy(targetURL)
			}
			if l.onHide != nil {
				l.onHide()
			}
		}
	case kindRun:
		id := l.jobs.start(e.Value)
		if id > 0 {
			l.query = ""
			l.rebuildAll()
			l.applyFilter()
			l.activeJobID = id
		}
	case kindCommand:
		if autoPaste {
			l.runCommand(e.Value)
		} else {
			l.statusMsg = "Copied command: " + e.Title
			if l.onCopy != nil {
				l.onCopy(e.Value)
			}
			if l.onHide != nil {
				l.onHide()
			}
		}
	case kindJob:
		if autoPaste {
			l.activeJobID = e.JobID
		} else {
			l.statusMsg = "Copied output"
			if l.onCopy != nil {
				l.onCopy(e.Value)
			}
			if l.onHide != nil {
				l.onHide()
			}
		}
	case kindSnippet, kindPrompt:
		if autoPaste {
			l.statusMsg = "Copied & pasting…"
			if !l.paste.available() {
				l.statusMsg = shortcutText("Copied — press Ctrl+V")
			}
			if l.onHide != nil {
				l.onHide()
			}
			if l.onPaste != nil {
				l.onPaste(e.Value)
			}
		} else {
			l.statusMsg = "Copied: " + e.Title
			if l.onCopy != nil {
				l.onCopy(e.Value)
			}
			if l.onHide != nil {
				l.onHide()
			}
		}
	}
}

func (l *launcher) openNewPrompt() {
	l.editor = promptEditorState{open: true}
	l.editorTitle.Focus()
}

func (l *launcher) openEditPrompt(e entry) {
	if e.Kind != kindPrompt {
		return
	}
	editPath := e.Path
	if e.ReadOnly {
		editPath = ""
	}
	l.editor = promptEditorState{
		open:     true,
		editPath: editPath,
		title:    e.Title,
		desc:     e.Detail,
		tags:     strings.Join(e.Tags, ", "),
		body:     e.Value,
	}
	l.editorTitle.Focus()
}

func (l *launcher) saveEditor() {
	savedPath, err := savePrompt(
		l.cfg.promptsDir,
		l.editor.editPath,
		l.editor.title,
		l.editor.desc,
		l.editor.tags,
		l.editor.body,
	)
	if err != nil {
		l.editor.errMsg = err.Error()
		return
	}
	l.editor = promptEditorState{}
	l.modeIdx = int(modePrompts)
	l.query = ""
	l.reloadFiles()
	for i, e := range l.filtered {
		if e.Path == savedPath {
			l.list.Choose(i)
			l.list.ScrollIntoView(i)
			break
		}
	}
	l.statusMsg = "Saved prompt"
	l.input.Focus()
}

func (l *launcher) cancelEditor() {
	l.editor = promptEditorState{}
	l.input.Focus()
}

func (l *launcher) removePrompt(e entry) {
	if e.Kind != kindPrompt || e.ReadOnly || e.Path == "" {
		return
	}
	if l.onConfirm != nil && !l.onConfirm("Delete prompt?", fmt.Sprintf("Remove %q from %s?", e.Title, filepath.Base(l.cfg.promptsDir))) {
		return
	}
	if err := deletePrompt(e.Path); err != nil {
		l.statusMsg = "Delete failed: " + err.Error()
		return
	}
	l.reloadFiles()
	l.statusMsg = "Deleted prompt"
}

func (l *launcher) openSaveCommand(cmd string, fromJobID int) {
	title := strings.TrimSpace(cmd)
	if len(title) > 36 {
		title = strings.TrimSpace(title[:36])
	}
	l.cmdEditor = commandEditorState{
		open:        true,
		title:       title,
		command:     strings.TrimSpace(cmd),
		returnJobID: fromJobID,
	}
	l.cmdEditorTitle.Focus()
}

func (l *launcher) openEditCommand(e entry) {
	if e.Kind != kindCommand {
		return
	}
	desc := e.Detail
	if desc == e.Value {
		desc = ""
	}
	l.cmdEditor = commandEditorState{
		open:    true,
		lineNum: e.LineNum,
		title:   e.Title,
		command: e.Value,
		desc:    desc,
	}
	l.cmdEditorTitle.Focus()
}

func (l *launcher) saveCmdEditor() {
	if err := saveCommand(l.cfg.commandsPath, l.cmdEditor.lineNum, l.cmdEditor.title, l.cmdEditor.command, l.cmdEditor.desc); err != nil {
		l.cmdEditor.errMsg = err.Error()
		return
	}
	savedTitle := strings.TrimSpace(l.cmdEditor.title)
	returnJobID := l.cmdEditor.returnJobID
	l.cmdEditor = commandEditorState{}
	l.reloadFiles()
	if returnJobID != 0 {
		l.activeJobID = returnJobID
		l.statusMsg = "Saved command"
		return
	}
	l.modeIdx = int(modeRun)
	l.query = ""
	l.applyFilter()
	for i, e := range l.filtered {
		if e.Kind == kindCommand && e.Title == savedTitle {
			l.list.Choose(i)
			l.list.ScrollIntoView(i)
			break
		}
	}
	l.statusMsg = "Saved command"
	l.input.Focus()
}

func (l *launcher) cancelCmdEditor() {
	returnJobID := l.cmdEditor.returnJobID
	l.cmdEditor = commandEditorState{}
	if returnJobID != 0 {
		l.activeJobID = returnJobID
		return
	}
	l.input.Focus()
}

func (l *launcher) removeCommand(e entry) {
	if e.Kind != kindCommand || e.Path == "" || e.LineNum < 1 {
		return
	}
	if l.onConfirm != nil && !l.onConfirm("Delete saved command?", fmt.Sprintf("Remove %q from %s?", e.Title, filepath.Base(l.cfg.commandsPath))) {
		return
	}
	if err := deleteCommand(e.Path, e.LineNum); err != nil {
		l.statusMsg = "Delete failed: " + err.Error()
		return
	}
	l.reloadFiles()
	l.statusMsg = "Deleted saved command"
}

func (l *launcher) iconForApp(e entry) *ui.Bitmap {
	if e.App == nil || e.App.Path == "" {
		return nil
	}
	if b, ok := l.icons[e.App.Path]; ok {
		return b
	}
	scale := 1.0
	for _, d := range mygo.Screen.Displays() {
		scale = max(scale, d.ScaleFactor)
	}
	var bmp *ui.Bitmap
	if data, err := mygo.Shell.FileIcon(e.App.Path, int(rowIconSize*scale)); err == nil {
		bmp, _ = ui.DecodeBitmap(data)
	}
	l.icons[e.App.Path] = bmp
	return bmp
}

func (l *launcher) ready() {
	if l.cfg.shortcut != "" {
		if err := mygo.GlobalShortcut.Register(l.cfg.shortcut, l.toggle); err != nil {
			l.shortcutStatus = "shortcut unavailable (use jdi toggle)"
			log.Printf("global shortcut %q failed: %v", l.cfg.shortcut, err)
		} else {
			l.shortcutStatus = l.cfg.shortcut
			log.Printf("global shortcut %q registered", l.cfg.shortcut)
		}
	} else {
		l.shortcutStatus = "use: jdi toggle"
	}

	win := mygo.NewWindow(mygo.WindowOptions{
		Title:         "Just Do it!",
		Panel:         true,
		Hidden:        true,
		Frameless:     true,
		Transparent:   true,
		Vibrancy:      mygo.VibrancyGlass,
		CornerRadius:  14,
		Width:         winWidth,
		Height:        winHeight,
		DisableResize: true,
		Content:       ui.View(l.view),
	})

	win.OnClose(func(e *mygo.CloseEvent) {
		if l.quitting {
			return
		}
		e.PreventDefault()
		l.hide()
	})
	if l.cfg.hideOnBlur {
		win.OnBlur(func() {
			if win.IsVisible() {
				l.hide()
			}
		})
	}

	l.win = win
	l.setUpTray()
	if l.cfg.showOnBoot {
		l.show()
	}

	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		mygo.GlobalShortcut.UnregisterAll()
		l.jobs.cancelAll()
		closeUinput()
	})
}

func (l *launcher) setUpTray() {
	tray, err := mygo.NewTray(mygo.TrayOptions{
		Icon:           trayIcon(),
		IconIsTemplate: true,
		ToolTip:        "Just Do it!",
	})
	if err != nil {
		log.Printf("no tray icon: %v", err)
		return
	}
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{Label: "Open jdi", Accelerator: l.cfg.shortcut, Click: func(*mygo.MenuItem, *mygo.Window) { l.show() }},
		{Label: "New Prompt…", Click: func(*mygo.MenuItem, *mygo.Window) {
			l.show()
			l.openNewPrompt()
		}},
		{Label: "Reload Files", Click: func(*mygo.MenuItem, *mygo.Window) { l.reloadFiles() }},
		mygo.Separator(),
		{Label: "Open at Login", Type: mygo.MenuItemCheckbox, ID: "login", Checked: mygo.App.OpenAtLogin(),
			Click: func(it *mygo.MenuItem, _ *mygo.Window) {
				if err := mygo.App.SetOpenAtLogin(it.Checked); err != nil {
					log.Printf("set open at login: %v", err)
				}
			}},
		mygo.Separator(),
		{Role: mygo.RoleQuit},
	})
	tray.SetMenu(menu)
	l.tray = tray
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		if l.tray != nil {
			l.tray.Destroy()
		}
	})
}

func shortcutText(s string) string {
	if runtime.GOOS != "darwin" {
		return s
	}
	r := strings.NewReplacer(
		"Ctrl+Enter", "⌘↵",
		"Ctrl+↵", "⌘↵",
		"Ctrl+N", "⌘N",
		"Ctrl+V", "⌘V",
	)
	return r.Replace(s)
}

func trayIcon() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	ink := color.NRGBA{R: 79, G: 124, B: 255, A: 255}
	if runtime.GOOS == "darwin" {
		ink = color.NRGBA{A: 255}
	}
	for y := range 32 {
		for x := range 32 {
			dx, dy := float64(x)-13, float64(y)-13
			if r := dx*dx + dy*dy; r >= 7*7 && r <= 10*10 {
				img.Set(x, y, ink)
			}
		}
	}
	for i := range 8 {
		draw.Draw(img, image.Rect(20+i, 20+i, 23+i, 23+i), image.NewUniform(ink), image.Point{}, draw.Src)
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

func (l *launcher) show() {
	if l.win == nil {
		return
	}
	d := mygo.Screen.DisplayNearestPoint(mygo.Screen.CursorScreenPoint())
	w, h := l.win.Size()
	if d.WorkArea.Width > 0 && d.WorkArea.Height > 0 {
		l.win.SetPosition(
			d.WorkArea.X+(d.WorkArea.Width-w)/2,
			d.WorkArea.Y+(d.WorkArea.Height-h)/3,
		)
	}
	l.editor = promptEditorState{}
	l.query = ""
	l.statusMsg = ""
	l.reloadFiles()
	l.loadAppsAsync()
	l.list.Choose(0)
	l.list.ScrollTo(0, ui.Start)
	l.input.Focus()
	l.win.Show()
	l.win.Focus()
	l.win.Invalidate()
}

func (l *launcher) hide() {
	if l.win == nil {
		return
	}
	l.win.Hide()
}

func (l *launcher) toggle() {
	if l.win == nil {
		return
	}
	if l.win.IsVisible() {
		l.hide()
	} else {
		l.show()
	}
}

func parseCommand(args []string) string {
	for i, arg := range args {
		if i == 0 && (arg == os.Args[0] || filepath.Base(arg) == "jdi") {
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		return arg
	}
	return "toggle"
}

func (l *launcher) handleSecondInstance(args []string, _ string) {
	cmd := parseCommand(args)
	mygo.RunOnMain(func() {
		switch cmd {
		case "show":
			l.show()
		case "hide":
			l.hide()
		case "reload":
			l.reloadFiles()
			if l.win != nil {
				l.win.Invalidate()
			}
		case "new-prompt":
			l.show()
			l.openNewPrompt()
		case "quit":
			l.quitting = true
			if l.win != nil {
				l.win.Close()
			}
			mygo.App.Quit()
		default:
			l.toggle()
		}
	})
}

func (l *launcher) view(c *ui.Context) {
	// Zero animation on a 100+/day keyboard launcher.
	c.DisableAnimations()

	t := c.Theme()
	p := c.Preferences()
	root := c.Root()
	translucent := !p.ReduceTransparency
	if translucent {
		root.Background(ui.Transparent)
	} else {
		root.Background(t.Background)
	}

	if c.Shortcut(ui.Ctrl, ui.KeyH) {
		l.showHelp = !l.showHelp
		if !l.showHelp && !l.editor.open && l.activeJobID == 0 {
			l.input.Focus(c)
		}
	}

	if l.showHelp {
		if c.Shortcut(0, ui.KeyEscape) {
			l.showHelp = false
			if !l.editor.open && l.activeJobID == 0 {
				l.input.Focus(c)
			}
		}
	}

	if l.editor.open {
		l.editorView(c, t)
		if l.showHelp {
			l.helpOverlay(c, t)
		}
		return
	}
	if l.cmdEditor.open {
		l.commandEditorView(c, t)
		if l.showHelp {
			l.helpOverlay(c, t)
		}
		return
	}
	if l.activeJobID != 0 {
		l.jobView(c, t)
		if l.showHelp {
			l.helpOverlay(c, t)
		}
		return
	}

	if !l.showHelp {
		if c.Shortcut(0, ui.KeyEscape) {
			if l.query != "" {
				l.query = ""
				l.applyFilter()
			} else if l.onHide != nil {
				l.onHide()
			}
		}
		if c.Shortcut(0, ui.KeyDown) || c.Shortcut(ui.Ctrl, ui.KeyN) {
			l.choose(l.chosen + 1)
		}
		if c.Shortcut(0, ui.KeyUp) || c.Shortcut(ui.Ctrl, ui.KeyP) {
			l.choose(l.chosen - 1)
		}
		if c.Shortcut(0, ui.KeyTab) {
			l.cycleMode(1)
		}
		if c.Shortcut(ui.Shift, ui.KeyTab) {
			l.cycleMode(-1)
		}
		if c.Shortcut(ui.Cmd, ui.KeyEnter) {
			l.handleCtrlEnter()
		}
		if c.Shortcut(0, ui.KeyEnter) {
			l.activate(true)
		}
		c.OnShortcut(ui.Cmd, ui.KeyN, l.openNewPrompt)
		c.OnShortcut(ui.Cmd, ui.KeyR, l.reloadFiles)
		c.OnShortcut(ui.Cmd, ui.KeyQ, mygo.App.Quit)
	}

	panelBg := t.Background
	surface := t.Surface
	borderCol := t.Border
	if translucent && !c.Vibrancy() {
		// Keep root transparent and apply alpha once to avoid compounding back to ~97% opaque.
		panelBg = t.Background.Alpha(0.74)
		surface = t.Surface.Alpha(0.32)
		if t.Dark {
			borderCol = ui.RGBA(255, 255, 255, 0.14)
		}
	} else if p.ReduceTransparency {
		surface = t.Background
	}

	ui.Column(c).
		Fill().
		Background(panelBg).
		Border(1, borderCol).
		Radius(14).
		Children(func() {
			l.headerBar(c, t, surface)
			ui.Divider(c)
			ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
				l.resultsList(c, t)
				if sel, ok := l.selectedEntry(); ok && (sel.Kind == kindPrompt || sel.Kind == kindSnippet || sel.Kind == kindSite || sel.Kind == kindApp || sel.Kind == kindJob || sel.Kind == kindRun || sel.Kind == kindCommand) {
					ui.Divider(c)
					l.previewPane(c, t, sel, surface)
				}
			})
			ui.Divider(c)
			l.footerBar(c, t, surface)
		})

	if l.showHelp {
		l.helpOverlay(c, t)
	}
}

func (l *launcher) headerBar(c *ui.Context, t *ui.Theme, surface ui.Color) {
	placeholder := "Search snippets, prompts, sites, apps…"
	switch l.mode {
	case modeSnippets:
		placeholder = "Filter snippets to copy…"
	case modePrompts:
		placeholder = "Filter reusable prompts…"
	case modeSites:
		placeholder = "Filter sites by name, URL, or description…"
	case modeApps:
		placeholder = "Filter installed apps…"
	case modeRun:
		placeholder = "Type a shell command and press Enter (Esc sends to bg)…"
	}

	ui.Column(c).Padding(12, 16, 10, 16).Gap(8).Background(surface).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconSearch).FontSize(18).TextColor(t.TextMuted).Shrink(0)
			input := ui.TextInputBase(c, &l.query).
				Bind(&l.input).
				Grow(1).
				MinWidth(0).
				FontSize(18).
				Placeholder(placeholder).
				Label("Search launcher")
			if input.Changed() {
				l.statusMsg = ""
				l.applyFilter()
				if len(l.filtered) > 0 {
					l.list.Choose(0)
					l.list.ScrollTo(0, ui.Start)
				}
			}
			if input.Submitted() {
				l.activate(true)
			}
			newBtn := ui.ButtonBase(c).
				Label("New Prompt").
				Tooltip(shortcutText("New Prompt (Ctrl+N)")).
				Padding(5, 8).
				Radius(6).
				Border(1, t.Border).
				Background(t.Background).
				Shrink(0).
				Children(func() {
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, iconPlus).FontSize(13).TextColor(t.TextMuted)
						ui.Text(c, "Prompt").FontSize(12).TextColor(t.Text)
					})
				})
			if newBtn.Clicked() {
				l.openNewPrompt()
			}
		})

		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			seg := ui.Segmented(c, &l.modeIdx, modeLabels...)
			if seg.Changed() {
				l.applyFilter()
				if len(l.filtered) > 0 {
					l.list.Choose(0)
					l.list.ScrollTo(0, ui.Start)
				}
				l.input.Focus(c)
			}
			ui.Spacer(c)
			if l.effectiveMode != l.mode {
				ui.Text(c, "prefix: "+modeLabels[l.effectiveMode]).
					FontSize(11).
					TextColor(t.Accent)
			} else if l.mode == modeAll {
				if n := l.jobs.runningCount(); n > 0 {
					ui.Text(c, fmt.Sprintf("%d bg running", n)).
						FontSize(11).
						TextColor(t.Accent).
						FontFeatures("tnum")
				} else {
					ui.Text(c, ": snippet  > prompt  w: site  a: app").
						FontSize(11).
						TextColor(t.TextMuted)
				}
			}
		})
	})
}

func (l *launcher) resultsList(c *ui.Context, t *ui.Theme) {
	l.list.Selected = &l.chosen
	l.list.KeepAccent = true
	l.list.Key = func(i int) any { return l.filtered[i].ID }
	l.list.Label = func(i int) string { return l.filtered[i].Title }

	list := ui.List(c, &l.list, len(l.filtered), func(i int) {
		l.resultRow(c, t, i)
	}).Grow(1).MinWidth(0).FillHeight().Padding(6).Children(func() {
		if len(l.filtered) == 0 {
			msg := "No matching items"
			if l.mode == modeApps && l.loadingApps {
				msg = "Loading installed apps…"
			}
			ui.Column(c).Fill().AlignItems(ui.Center).Justify(ui.Center).Gap(6).Padding(24).Children(func() {
				ui.Text(c, msg).FontSize(14).TextColor(t.TextMuted)
				if l.mode == modePrompts {
					btn := ui.Button(c, "Create Prompt")
					if btn.Clicked() {
						l.openNewPrompt()
					}
				}
			})
		}
	})
	if list.Submitted() {
		l.activate(true)
	}
}

func badgeColors(t *ui.Theme, k entryKind) (bg, fg ui.Color) {
	if t.Dark {
		switch k {
		case kindSnippet:
			return ui.RGBA(245, 199, 126, 0.14), ui.Hex("#F5C77E")
		case kindPrompt:
			return ui.RGBA(196, 181, 253, 0.15), ui.Hex("#C4B5FD")
		case kindSite:
			return ui.RGBA(125, 211, 252, 0.14), ui.Hex("#7DD3FC")
		case kindApp:
			return ui.RGBA(134, 239, 172, 0.14), ui.Hex("#86EFAC")
		case kindRun, kindJob:
			return ui.RGBA(251, 146, 60, 0.15), ui.Hex("#FDBA74")
		case kindCommand:
			return ui.RGBA(45, 212, 191, 0.15), ui.Hex("#5EEAD4")
		}
	} else {
		switch k {
		case kindSnippet:
			return ui.RGBA(217, 119, 6, 0.12), ui.Hex("#9A5B00")
		case kindPrompt:
			return ui.RGBA(124, 58, 237, 0.10), ui.Hex("#5B21B6")
		case kindSite:
			return ui.RGBA(2, 132, 199, 0.10), ui.Hex("#0369A1")
		case kindApp:
			return ui.RGBA(22, 163, 74, 0.10), ui.Hex("#166534")
		case kindRun, kindJob:
			return ui.RGBA(234, 88, 12, 0.10), ui.Hex("#9A3412")
		case kindCommand:
			return ui.RGBA(13, 148, 136, 0.10), ui.Hex("#115E59")
		}
	}
	return t.Surface, t.TextMuted
}

func (l *launcher) resultRow(c *ui.Context, t *ui.Theme, i int) {
	if i < 0 || i >= len(l.filtered) {
		return
	}
	e := l.filtered[i]
	active := c.WindowActive()
	selected := i == l.chosen

	bg := ui.Transparent
	titleCol := t.Text
	mutedCol := t.TextMuted
	badgeBg, badgeFg := badgeColors(t, e.Kind)
	iconCol := badgeFg.Alpha(0.90)

	if selected {
		if active {
			bg = t.Accent.Alpha(0.90)
			titleCol = t.AccentText
			mutedCol = t.AccentText.Alpha(0.78)
			badgeBg = t.AccentText.Alpha(0.18)
			badgeFg = t.AccentText
			iconCol = t.AccentText
		} else {
			bg = t.InactiveAccent.Alpha(0.35)
		}
	}

	ui.Row(c).
		FillWidth().
		Padding(7, 10).
		Gap(10).
		AlignItems(ui.Center).
		Radius(8).
		Background(bg).
		Children(func() {
			switch e.Kind {
			case kindApp:
				if bmp := l.iconForApp(e); bmp != nil {
					ui.Image(c, bmp).Size(rowIconSize, rowIconSize).Shrink(0)
				} else {
					ui.Icon(c, iconApp).FontSize(16).TextColor(iconCol).Shrink(0)
				}
			case kindSnippet:
				ui.Icon(c, iconSnippet).FontSize(16).TextColor(iconCol).Shrink(0)
			case kindPrompt:
				ui.Icon(c, iconPrompt).FontSize(16).TextColor(iconCol).Shrink(0)
			case kindSite:
				ui.Icon(c, iconGlobe).FontSize(16).TextColor(iconCol).Shrink(0)
			case kindRun, kindJob:
				ui.Icon(c, iconTerminal).FontSize(16).TextColor(iconCol).Shrink(0)
			case kindCommand:
				ui.Icon(c, iconBookmark).FontSize(16).TextColor(iconCol).Shrink(0)
			}

			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				titleEl := ui.Text(c, e.Title).FontSize(13).TextColor(titleCol).SingleLine()
				if titleEl.Truncated() {
					titleEl.Tooltip(e.Title)
				}
				sub := e.Detail
				if e.Kind == kindSite && e.IsSearch && e.SearchQuery != "" {
					sub = fmt.Sprintf("Search: %q", e.SearchQuery)
				}
				if sub != "" && sub != e.Title {
					detEl := ui.Text(c, sub).FontSize(11).TextColor(mutedCol).SingleLine()
					if detEl.Truncated() {
						detEl.Tooltip(sub)
					}
				}
			})

			badgeLabel := e.Kind.label()
			if e.Kind == kindSite && e.IsSearch {
				badgeLabel = "Search"
			} else if e.Kind == kindJob {
				badgeLabel = e.JobStatus.label()
				if !selected {
					badgeBg, badgeFg = jobStatusColors(t, e.JobStatus)
				}
			}
			ui.Text(c, badgeLabel).
				FontSize(10).
				TextColor(badgeFg).
				Background(badgeBg).
				Padding(2, 6).
				Radius(4).
				Shrink(0)
		})
}

func (l *launcher) previewPane(c *ui.Context, t *ui.Theme, e entry, surface ui.Color) {
	ui.Column(c).
		Width(290).
		Shrink(0).
		FillHeight().
		Padding(12, 14).
		Gap(10).
		Background(surface).
		Children(func() {
			ui.Column(c).Gap(4).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					_, kindFg := badgeColors(t, e.Kind)
					ui.Text(c, strings.ToUpper(e.Kind.label())).
						FontSize(10).
						TextColor(kindFg).
						LetterSpacing(0.6)
					ui.Spacer(c)
					if e.Source != "" {
						ui.Text(c, e.Source).FontSize(10).TextColor(t.TextMuted).SingleLine()
					}
				})
				titleEl := ui.Text(c, e.Title).FontSize(15).TextColor(t.Text).MaxLines(2).Balance()
				if titleEl.Truncated() {
					titleEl.Tooltip(e.Title)
				}
				if len(e.Tags) > 0 {
					ui.Row(c).Gap(4).Wrap().Children(func() {
						for _, tag := range e.Tags {
							ui.Text(c, "#"+tag).
								FontSize(10).
								TextColor(t.TextMuted).
								Background(t.Background).
								Padding(1, 6).
								Radius(4)
						}
					})
				}
			})

			ui.Divider(c)

			if e.Kind == kindApp {
				ui.Column(c).Grow(1).Gap(6).Children(func() {
					ui.Text(c, e.Detail).FontSize(12).TextColor(t.TextMuted).Selectable()
					ui.Text(c, e.Path).FontSize(11).TextColor(t.TextMuted).Selectable()
				})
				launchBtn := ui.Button(c, "Launch App")
				if launchBtn.Clicked() {
					l.activate(false)
				}
				return
			}

			if e.Kind == kindRun {
				ui.Column(c).Grow(1).Gap(8).Children(func() {
					ui.Text(c, e.Value).FontSize(12).TextColor(t.Text).Selectable().FillWidth()
					ui.Text(c, "Runs via sh -c in foreground. Press Esc anytime to keep it running in the background.").
						FontSize(11).LineHeight(1.45).TextColor(t.TextMuted).FillWidth()
				})
				ui.Divider(c)
				runBtn := ui.Button(c, "Run")
				if runBtn.Clicked() {
					l.activate(true)
				}
				return
			}

			if e.Kind == kindJob {
				snap, ok := l.jobs.get(e.JobID)
				out := e.Value
				if ok && out == "" {
					out = "(no output yet)"
				}
				ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
					ui.Text(c, out).FontSize(11).LineHeight(1.4).TextColor(t.Text).Selectable().FillWidth()
				})
				ui.Divider(c)
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					fgBtn := ui.Button(c, "Foreground").Grow(1)
					if fgBtn.Clicked() {
						l.activeJobID = e.JobID
					}
					saveBtn := ui.ButtonBase(c).
						Label("Save command").
						Tooltip("Bookmark command with description").
						Padding(6, 8).
						Radius(6).
						Border(1, t.Border).
						Background(t.Background).
						Children(func() {
							ui.Icon(c, iconBookmark).FontSize(13).TextColor(t.Text)
						})
					if saveBtn.Clicked() {
						l.openSaveCommand(e.Title, 0)
					}
					if ok && snap.Status == jobRunning {
						stopBtn := ui.Button(c, "Stop")
						if stopBtn.Clicked() {
							l.jobs.cancel(e.JobID)
						}
					} else {
						copyBtn := ui.ButtonBase(c).
							Label("Copy output").
							Tooltip(shortcutText("Copy output (Ctrl+Enter)")).
							Padding(6, 8).
							Radius(6).
							Border(1, t.Border).
							Background(t.Background).
							Children(func() {
								ui.Icon(c, iconCopy).FontSize(13).TextColor(t.Text)
							})
						if copyBtn.Clicked() {
							l.activate(false)
						}
						delBtn := ui.ButtonBase(c).
							Label("Remove job").
							Tooltip("Remove from list").
							Padding(6, 8).
							Radius(6).
							Border(1, t.Border).
							Background(t.Background).
							Children(func() {
								ui.Icon(c, iconTrash).FontSize(13).TextColor(t.TextMuted)
							})
						if delBtn.Clicked() {
							l.jobs.remove(e.JobID)
						}
					}
				})
				return
			}

			if e.Kind == kindCommand {
				ui.Column(c).Grow(1).Gap(8).Children(func() {
					if e.Detail != "" && e.Detail != e.Value {
						ui.Text(c, e.Detail).FontSize(12).LineHeight(1.45).TextColor(t.Text).Selectable().FillWidth()
					}
					ui.Text(c, e.Value).FontSize(12).TextColor(t.TextMuted).Selectable().FillWidth()
				})
				ui.Divider(c)
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					runBtn := ui.Button(c, "Run").Grow(1)
					if runBtn.Clicked() {
						l.activate(true)
					}
					copyBtn := ui.ButtonBase(c).
						Label("Copy command").
						Tooltip("Copy command").
						Padding(6, 8).
						Radius(6).
						Border(1, t.Border).
						Background(t.Background).
						Children(func() {
							ui.Icon(c, iconCopy).FontSize(13).TextColor(t.Text)
						})
					if copyBtn.Clicked() {
						l.activate(false)
					}
					editBtn := ui.ButtonBase(c).
						Label("Edit command").
						Tooltip("Edit name, command, or description").
						Padding(6, 8).
						Radius(6).
						Border(1, t.Border).
						Background(t.Background).
						Children(func() {
							ui.Icon(c, iconEdit).FontSize(13).TextColor(t.Text)
						})
					if editBtn.Clicked() {
						l.openEditCommand(e)
					}
					delBtn := ui.ButtonBase(c).
						Label("Delete command").
						Tooltip("Delete saved command").
						Padding(6, 8).
						Radius(6).
						Border(1, t.Border).
						Background(t.Background).
						Children(func() {
							ui.Icon(c, iconTrash).FontSize(13).TextColor(t.TextMuted)
						})
					if delBtn.Clicked() {
						l.removeCommand(e)
					}
				})
				return
			}

			if e.Kind == kindSite {
				resolved := resolveSiteURL(e.Value, e.SearchQuery)
				ui.Column(c).Grow(1).Gap(8).Children(func() {
					if e.IsSearch && e.SearchQuery != "" {
						ui.Text(c, fmt.Sprintf("Query: %q", e.SearchQuery)).FontSize(12).TextColor(t.Accent).Selectable().FillWidth()
					} else if e.Detail != "" && e.Detail != e.Value {
						ui.Text(c, e.Detail).FontSize(12).LineHeight(1.45).TextColor(t.Text).Selectable().FillWidth()
					}
					ui.Text(c, resolved).FontSize(12).TextColor(t.TextMuted).Selectable().FillWidth()
				})
				ui.Divider(c)
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					btnLabel := "Open"
					if e.IsSearch && e.SearchQuery != "" {
						btnLabel = "Search"
					}
					openBtn := ui.Button(c, btnLabel).Grow(1)
					if openBtn.Clicked() {
						l.activate(true)
					}
					copyBtn := ui.ButtonBase(c).
						Label("Copy URL").
						Tooltip(shortcutText("Copy URL (Ctrl+Enter)")).
						Padding(6, 8).
						Radius(6).
						Border(1, t.Border).
						Background(t.Background).
						Children(func() {
							ui.Icon(c, iconCopy).FontSize(13).TextColor(t.Text)
						})
					if copyBtn.Clicked() {
						l.activate(false)
					}
				})
				return
			}

			ui.Scroll(c).Grow(1).MinHeight(0).Children(func() {
				ui.Text(c, e.Value).
					FontSize(12).
					LineHeight(1.45).
					TextColor(t.Text).
					Selectable().
					FillWidth()
			})

			ui.Divider(c)

			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				primaryLabel := "Paste"
				if !l.paste.available() {
					primaryLabel = "Copy"
				}
				pasteBtn := ui.Button(c, primaryLabel).Grow(1)
				if pasteBtn.Clicked() {
					l.activate(true)
				}

				if l.paste.available() {
					copyBtn := ui.ButtonBase(c).
						Label("Copy only").
						Tooltip(shortcutText("Copy to clipboard (Ctrl+Enter)")).
						Padding(6, 8).
						Radius(6).
						Border(1, t.Border).
						Background(t.Background).
						Children(func() {
							ui.Icon(c, iconCopy).FontSize(13).TextColor(t.Text)
						})
					if copyBtn.Clicked() {
						l.activate(false)
					}
				}

				if e.Kind == kindPrompt {
					editBtn := ui.ButtonBase(c).
						Label("Edit prompt").
						Tooltip("Edit prompt").
						Padding(6, 8).
						Radius(6).
						Border(1, t.Border).
						Background(t.Background).
						Children(func() {
							ui.Icon(c, iconEdit).FontSize(13).TextColor(t.Text)
						})
					if editBtn.Clicked() {
						l.openEditPrompt(e)
					}
					if !e.ReadOnly {
						delBtn := ui.ButtonBase(c).
							Label("Delete prompt").
							Tooltip("Delete prompt").
							Padding(6, 8).
							Radius(6).
							Border(1, t.Border).
							Background(t.Background).
							Children(func() {
								ui.Icon(c, iconTrash).FontSize(13).TextColor(t.TextMuted)
							})
						if delBtn.Clicked() {
							l.removePrompt(e)
						}
					}
				}
			})
		})
}

func (l *launcher) footerBar(c *ui.Context, t *ui.Theme, surface ui.Color) {
	countLabel := fmt.Sprintf("%d items", len(l.filtered))
	if len(l.filtered) == 1 {
		countLabel = "1 item"
	} else if len(l.filtered) > 0 && l.chosen >= 0 && l.chosen < len(l.filtered) {
		countLabel = fmt.Sprintf("%d/%d items", l.chosen+1, len(l.filtered))
	}

	ui.Row(c).Padding(7, 16).Gap(12).AlignItems(ui.Center).Background(surface).Children(func() {
		ui.Text(c, countLabel).FontSize(11).TextColor(t.TextMuted).FontFeatures("tnum").Shrink(0)
		if l.statusMsg != "" {
			ui.Text(c, l.statusMsg).FontSize(11).TextColor(t.Accent).SingleLine()
		} else {
			ui.Text(c, l.paste.statusLabel()).FontSize(11).TextColor(t.TextMuted).SingleLine()
		}
		ui.Spacer(c)
		ui.Text(c, shortcutText("↑↓ Move  Tab Mode  ↵ Open  Ctrl+↵ Run  Ctrl+H Help")).
			FontSize(11).
			TextColor(t.TextMuted).
			Shrink(0)
	})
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
	l.activeJobID = 0
	l.modeIdx = int(modeRun)
	l.rebuildAll()
	l.applyFilter()
	l.input.Focus()
}

func (l *launcher) jobView(c *ui.Context, t *ui.Theme) {
	snap, ok := l.jobs.get(l.activeJobID)
	if !ok {
		l.sendJobToBackground()
		return
	}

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

	bg := t.Background
	borderCol := t.Border
	if !c.Preferences().ReduceTransparency && !c.Vibrancy() {
		bg = t.Background.Alpha(0.78)
		if t.Dark {
			borderCol = ui.RGBA(255, 255, 255, 0.14)
		}
	}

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
							l.activeJobID = newID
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
					Placeholder("e.g. journalctl --user -u jdi.service -f").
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

func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Printf("Just Do it! (jdi) %s\n", version)
		return
	}

	cfg, showVersion, err := resolveConfig(os.Args[1:], os.Getenv)
	if err != nil {
		log.Fatal(err)
	}
	if showVersion {
		fmt.Printf("Just Do it! (jdi) %s\n", version)
		return
	}

	mygo.App.SetName("Just Do it!")
	if !mygo.App.RequestSingleInstanceLock() {
		os.Exit(0)
	}

	app := newLauncher(cfg)
	mygo.App.SetActivationPolicy(mygo.ActivationPolicyAccessory)
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.OnBeforeQuit(func(*mygo.QuitEvent) { app.quitting = true })
	mygo.App.OnQuitCanceled(func() { app.quitting = false })
	mygo.App.OnSecondInstance(app.handleSecondInstance)
	mygo.App.WhenReady(app.ready)

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
