package viewmodel

import (
	"bytes"
	"encoding/base64"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/internal/hostenv"
	"crude/tui/ui"
	"crude/tui/window"
	"crude/workspace/pathbrowse"
)

// OSC 72: https://sw.kovidgoyal.net/kitty/dnd-protocol/. Only copies are
// accepted. The remote terminal is asked for numbered entries of its offer,
// never a filesystem path supplied by another machine.
const dropPrefix = "\x1b]72;"
const dropEnd = "\x1b\\"
const browserDropWindow = 192 << 10

func (v *viewerFeature) configureDrops() {
	v.ssh = hostenv.SSHSession(os.Getenv)
	v.measureDropGrid = runtime.GOOS == "windows" && os.Getenv("WT_SESSION") != "" && os.Getenv("TMUX") == "" && os.Getenv("STY") == ""
	if v.measureDropGrid && !v.ssh {
		v.gutter = 1 // Windows Terminal keeps the room of its scrollbar
	}
	v.nativeDrops = os.Getenv("TMUX") == "" && os.Getenv("STY") == "" &&
		(os.Getenv("TERM") == "xterm-kitty" || os.Getenv("KITTY_WINDOW_ID") != "")
}

type terminalDrop struct {
	mime    int
	id      string // browser offer nonce; native Kitty has one active offer
	stream  bool
	waiting bool
	last    time.Time
	item    int
	chunks  [][]byte
	size    int
	more    bool
	carry   string
}

func (t *terminalDrop) reply(fields string) string {
	if t.id != "" {
		fields += ":i=" + t.id
	}
	return dropPrefix + "t=r:" + fields + dropEnd
}
func (t *terminalDrop) finish(ok bool) string {
	if ok {
		return t.reply("o=1")
	}
	return t.reply("o=0")
}
func (t *terminalDrop) request(item, offset int) tea.Cmd {
	t.last = time.Now()
	t.waiting = true
	t.item = item
	fields := "x=" + strconv.Itoa(t.mime)
	if item > 0 {
		fields += ":y=" + strconv.Itoa(item)
	}
	if t.id != "" {
		fields += ":p=" + strconv.Itoa(offset)
	}
	return tea.Raw(t.reply(fields))
}

// Resolve the actual release against the current mounted components. A
// floating surface obscures its entire footprint. A tree file receives its
// sibling, not a child of the file. Headers and dividers have no destination.
type desktopDestination struct {
	action dropAction
	group  window.GroupID
	dir    string
}

func (m *App) desktopDestinationAt(x, y int) desktopDestination {
	none := desktopDestination{}
	if x < 0 || y < 0 || x >= m.width || y >= m.height || m.Win == nil || m.rootHost == nil {
		return none
	}
	if m.focusedPopup() != nil {
		return none
	}
	g := m.paneWindowGroupAt(x, y)
	if g == nil {
		if m.windowManager != nil && m.windowManager.WindowAt(x, y) != nil {
			return none
		}
		if m.tree.screen != nil && m.sidebarHostVisible() {
			if rect, ok := m.rootHost.ScreenRect(m.tree.screen.ID()); ok && rect.Contains(x, y) {
				if y-rect.Y < m.tree.screen.BodyTop() || m.fileOnly() {
					return none
				}
				dir := m.ws.RootPath()
				if node := m.tree.screen.NodeAtLocalY(y - rect.Y); node != nil {
					dir = desktopDirectory(node.Path, node.IsDir)
				}
				return desktopDestination{action: dropCopy, dir: dir}
			}
		}
		g = m.panes.paneAt(x, y)
	}
	if g == nil || !g.body.Contains(x, y) || g.deck.Contains(x, y) || m.isSettingsWindow(g.id) {
		return none
	}
	if g.input.Contains(x, y) {
		return desktopDestination{action: dropAttach, group: g.id}
	}
	return desktopDestination{action: dropOpen, group: g.id}
}

func (m *App) terminalOffer(meta map[string]string, payload string) tea.Cmd {
	m.viewer.offerGhost = ui.DragGhost{}
	x, ex := strconv.Atoi(meta["x"])
	y, ey := strconv.Atoi(meta["y"])
	move := meta["t"] == "m"
	if move && x == -1 && y == -1 {
		m.viewer.offerMIME = ""
		return nil
	}
	if payload != "" || !move {
		m.viewer.offerMIME = payload
	}
	mime := slices.Index(strings.Fields(m.viewer.offerMIME), "text/uri-list") + 1
	dest := m.desktopDestinationAt(x, y)
	accept := ex == nil && ey == nil && dest.action != "" && mime != 0 && m.viewer.drop == nil && (meta["o"] == "1" || meta["o"] == "3")
	if move {
		if ex == nil && ey == nil && x >= 0 && y >= 0 && x < m.width && y < m.height && m.viewer.drop == nil {
			m.previewDesktopDrop(x, y, dest, accept)
		}
		if m.viewer.hosted != nil {
			return nil
		}
		if !accept {
			return tea.Raw(dropPrefix + "t=m:o=0" + dropEnd)
		}
		return tea.Raw(dropPrefix + "t=m:o=1;text/uri-list" + dropEnd)
	}
	m.viewer.offerMIME = ""
	t := &terminalDrop{mime: mime, stream: m.viewer.hosted != nil || m.viewer.ssh}
	if m.viewer.hosted != nil {
		if id, err := strconv.ParseUint(meta["i"], 10, 32); err != nil || id == 0 {
			return nil
		}
		t.id = meta["i"]
	}
	if !accept {
		return tea.Raw(t.finish(false))
	}
	d := m.positionedDrop(dest, x, y)
	if d == nil {
		return tea.Raw(t.finish(false))
	}
	d.transfer = t
	d.remote = d.remote || t.stream
	if !d.acceptsDestination(m) {
		m.Feedback.NotifyInfo("Open a workspace or a session first. Then drop the files again.")
		return tea.Raw(t.finish(false))
	}
	m.viewer.drop = d
	m.showDesktopDrop(d)
	return t.request(0, 0)
}

func (m *App) previewDesktopDrop(x, y int, dest desktopDestination, accept bool) {
	ghost := ui.DragGhost{Label: "Files", X: x, Y: y, Blocked: !accept}
	remote := !m.localFileHost() || m.viewer.ssh || m.viewer.hosted != nil
	switch {
	case !accept:
		ghost.Intent = "Choose another target"
	case dest.action == dropCopy:
		_, folder := pathbrowse.SplitHostPath(dest.dir)
		if folder == "" || dest.dir == m.ws.RootPath() {
			folder = "workspace"
		}
		ghost.Intent = "Copy to " + folder
		if remote {
			ghost.Intent = "Upload to " + folder
		}
	case dest.action == dropAttach:
		ghost.Intent = "Attach to draft"
	case remote:
		ghost.Intent = "Upload and open"
	default:
		ghost.Intent = "Open here"
	}
	m.viewer.offerGhost = ghost
}

func (m *App) positionedDrop(dest desktopDestination, x, y int) *desktopDrop {
	if dest.action == "" {
		return nil
	}
	if dest.group != 0 && dest.group != m.Win.ActiveGroup() {
		if m.Win.IsFloating(dest.group) {
			m.activatePaneWindow(dest.group)
		} else {
			m.activatePaneAt(x, y)
		}
		if m.Win.ActiveGroup() != dest.group {
			return nil
		}
	}
	d := m.newDesktopDrop()
	d.preferred = dest.action
	if dest.dir != "" {
		d.directory = dest.dir
	}
	if d.preferred == dropAttach {
		// The mounted composer, not the previously focused question deck.
		d.target = m.sessionDraft()
		d.store = d.target.store()
		d.epoch = d.target.model.DraftEpoch()
	} else {
		d.target = composerTarget{}
		d.store = nil
	}
	return d
}

func dropFields(raw string) (map[string]string, string, bool) {
	raw, ok := strings.CutPrefix(raw, dropPrefix)
	if !ok {
		return nil, "", false
	}
	if prefix, found := strings.CutSuffix(raw, dropEnd); found {
		raw = prefix
	} else if raw, ok = strings.CutSuffix(raw, "\a"); !ok {
		return nil, "", false
	}
	fields, payload, _ := strings.Cut(raw, ";")
	if len(fields) > 256 || len(payload) > 4096 {
		return nil, "", false
	}
	meta := map[string]string{}
	for part := range strings.SplitSeq(fields, ":") {
		k, v, ok := strings.Cut(part, "=")
		if !ok || len(k) != 1 || v == "" || meta[k] != "" {
			return nil, "", false
		}
		meta[k] = v
	}
	return meta, payload, true
}

func (m *App) receiveTerminalDrop(raw string) tea.Cmd {
	if m.viewer.hosted == nil && !m.viewer.nativeDrops {
		return nil
	}
	meta, payload, ok := dropFields(raw)
	if !ok {
		return nil
	}
	if meta["t"] == "o" {
		return m.kittyDragRequest(meta)
	}
	if meta["t"] == "m" || meta["t"] == "M" {
		return m.terminalOffer(meta, payload)
	}
	d := m.viewer.drop
	if d == nil || !d.current(m) || d.transfer == nil {
		return nil
	}
	t := d.transfer
	if t.id != "" && meta["i"] != t.id {
		return nil
	}
	if meta["t"] == "R" {
		m.failDesktopDrop("The terminal could not read the file. Check access and drop it again.")
		return nil
	}
	if !t.waiting {
		return nil
	}
	if meta["t"] != "r" && (!t.more || meta["t"] != "") {
		return nil
	}
	// Only the first chunk is required to carry the MIME and item indexes.
	if !t.more || t.id != "" || meta["x"] != "" || meta["y"] != "" || meta["X"] != "" {
		if meta["x"] != strconv.Itoa(t.mime) || (meta["y"] != "" || t.item > 0) && meta["y"] != strconv.Itoa(t.item) {
			m.failDesktopDrop("The file order changed. Drop the files again.")
			return nil
		}
		if t.item > 0 && meta["X"] != "" && meta["X"] != "0" {
			m.failDesktopDrop("Drop regular files, not folders or links.")
			return nil
		}
		if t.item == 0 && meta["X"] == "1" {
			t.stream = true
			d.remote = true
		}
	}
	if t.id != "" {
		size, err := strconv.Atoi(meta["s"])
		if err != nil || size < 0 || size > coreprotocol.ReferenceMaxBytes || meta["p"] != strconv.Itoa(t.size) || t.size > 0 && d.total.Load() != int64(size) {
			m.failDesktopDrop("The transfer changed. Drop the files again.")
			return nil
		}
		d.total.Store(int64(size))
	}
	t.last = time.Now()
	t.more = meta["m"] == "1"
	final := payload == "" && !t.more
	limit := coreprotocol.ReferenceMaxBytes
	if t.item == 0 {
		limit = maxDropList
	}
	if !t.decode(payload, limit) || t.id != "" && (int64(t.size) > d.total.Load() || final && int64(t.size) != d.total.Load()) {
		m.failDesktopDrop("Invalid or oversized drop. Choose files up to 64 MiB each.")
		return nil
	}
	if !final {
		if t.item > 0 {
			d.sent.Store(int64(t.size))
		}
		if t.id != "" && t.size > 0 && t.size%browserDropWindow == 0 && int64(t.size) < d.total.Load() {
			return t.request(t.item, t.size)
		}
		// Ingest every byte immediately. Only the progress display needs a
		// frame, not each of the 64 messages in a browser window.
		return m.requestCoalescedFrame(t.last)
	}
	t.waiting = false
	chunks := t.chunks
	t.chunks = nil
	t.size = 0
	if t.item == 0 {
		if !d.acceptsDestination(m) {
			m.failDesktopDrop("Open a workspace or a session first. Then drop the files again.")
			return nil
		}
		text := string(bytes.Join(chunks, nil))
		if !strings.HasPrefix(text, "file:") && !strings.HasPrefix(text, "#") {
			m.failDesktopDrop("Drop local files, not web links.")
			return nil
		}
		d.paths = desktopPaths(text, runtime.GOOS == "windows" && !t.stream)
		if len(d.paths) == 0 {
			m.failDesktopDrop("Choose up to 128 local files and drop them again.")
			return nil
		}
		m.reviewDesktopDrop(d)
		return nil
	}
	if len(chunks) == 0 {
		chunks = [][]byte{{}}
	}
	return m.storeDroppedFile(d, chunks)
}

// Decode a bounded chunk without growing or copying an entire file on Update.
// A quartet can straddle frames, and the final one need not have padding.
func (t *terminalDrop) decode(payload string, limit int) bool {
	encoded := t.carry + payload
	t.carry = ""
	if t.more {
		n := len(encoded) / 4 * 4
		t.carry = encoded[n:]
		encoded = encoded[:n]
	}
	if encoded == "" {
		return true
	}
	encoding := base64.RawStdEncoding
	if strings.HasSuffix(encoded, "=") {
		encoding = base64.StdEncoding
	}
	data, err := encoding.Strict().DecodeString(encoded)
	if err != nil || t.size+len(data) > limit || len(t.chunks) >= 32768 || len(data) == 0 {
		return false
	}
	t.chunks = append(t.chunks, data)
	t.size += len(data)
	return true
}
