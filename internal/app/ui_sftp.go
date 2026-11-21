package app

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/pkg/sftp"

	"mygoterm/internal/sshx"
	"mygoterm/locales"
)

type fileEntry struct {
	name string
	dir  bool
}
type filePane struct {
	dir, input, selected string
	entries              []fileEntry
}
type fileTask struct {
	source, destination string
	download, replace   bool
}
type remoteEdit struct {
	path, original string
	state          editor.State
	discard        bool
}
type fileBrowser struct {
	visible       bool
	local, remote filePane
	err, status   string
	cancel        context.CancelFunc
	queue         []fileTask
	pending       []string
	conflict      bool
	edit          *remoteEdit
}

func (a *app) openFiles() {
	if a.active < 0 || a.active >= len(a.tabs) {
		return
	}
	t := a.tabs[a.active]
	if t.state != tabConnected || t.sess == nil {
		a.toast = a.msg(nil).SftpConnectFirst()
		return
	}
	if t.files != nil {
		t.files.visible = true
		return
	}
	t.files = &fileBrowser{visible: true}
	a.listFiles(t, "", "")
}

// fileJob applies results on the UI thread only while the same browser is
// attached. One job at a time keeps navigation and transfers ordered.
func (a *app) fileJob(t *tab, status string, work func(context.Context, *sftp.Client) error, finish func(error)) {
	b := t.files
	if b == nil || b.cancel != nil || t.sess == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	b.err = ""
	b.status = status
	session := t.sess
	go func() {
		err := session.WithSFTP(ctx, func(c *sftp.Client) error { return work(ctx, c) })
		cancel()
		a.post(func() {
			if t.files != b {
				return
			}
			b.cancel = nil
			b.status = ""
			if err != nil {
				b.err = err.Error()
			}
			finish(err)
		})
	}()
}

func sortFileEntries(list []fileEntry) {
	slices.SortFunc(list, func(x, y fileEntry) int {
		if x.dir != y.dir {
			if x.dir {
				return -1
			}
			return 1
		}
		return cmp.Compare(x.name, y.name)
	})
}

func (a *app) listFiles(t *tab, localDir, remoteDir string) {
	b := t.files
	var local, remote filePane
	a.fileJob(t, a.msg(nil).SftpLoading(), func(ctx context.Context, c *sftp.Client) error {
		var err error
		if localDir == "" {
			localDir, err = os.UserHomeDir()
			if err != nil {
				return err
			}
		}
		localDir, err = filepath.Abs(localDir)
		if err != nil {
			return err
		}
		rows, err := os.ReadDir(localDir)
		if err != nil {
			return err
		}
		local.dir, local.input = localDir, localDir
		for _, r := range rows {
			local.entries = append(local.entries, fileEntry{r.Name(), r.IsDir()})
		}
		sortFileEntries(local.entries)
		if remoteDir == "" {
			remoteDir, err = c.Getwd()
		} else {
			remoteDir, err = c.RealPath(remoteDir)
		}
		if err != nil {
			return err
		}
		items, err := c.ReadDirContext(ctx, remoteDir)
		if err != nil {
			return err
		}
		remote.dir, remote.input = remoteDir, remoteDir
		for _, r := range items {
			n := r.Name()
			if !filepath.IsLocal(n) || filepath.Base(n) != n || n == "." {
				continue
			}
			remote.entries = append(remote.entries, fileEntry{n, r.IsDir()})
		}
		sortFileEntries(remote.entries)
		return nil
	}, func(err error) {
		if err != nil {
			b.pending = nil
			return
		}
		b.local, b.remote = local, remote
		if len(b.pending) > 0 {
			paths := b.pending
			b.pending = nil
			a.queueUploads(t, paths)
		}
	})
}

func (a *app) droppedFiles(t *tab, paths []string) bool {
	if len(paths) == 0 || t.sess == nil || t.state != tabConnected {
		return false
	}
	if t.files == nil {
		t.files = &fileBrowser{visible: true, pending: slices.Clone(paths)}
		a.listFiles(t, "", "")
		return true
	}
	b := t.files
	b.visible = true
	if b.cancel != nil || b.conflict || b.edit != nil {
		a.toast = a.msg(nil).SftpFinishCurrent()
		return true
	}
	if b.remote.dir == "" {
		b.pending = slices.Clone(paths)
		a.listFiles(t, b.local.dir, "")
		return true
	}
	a.queueUploads(t, paths)
	return true
}

func (a *app) queueUploads(t *tab, paths []string) {
	b := t.files
	for _, src := range paths {
		b.queue = append(b.queue, fileTask{source: src, destination: path.Join(b.remote.dir, filepath.Base(src))})
	}
	a.nextTransfer(t)
}

func (a *app) nextTransfer(t *tab) {
	b := t.files
	if len(b.queue) == 0 {
		a.listFiles(t, b.local.dir, b.remote.dir)
		return
	}
	m := a.msg(nil)
	job := b.queue[0]
	name := filepath.Base(job.source)
	a.fileJob(t, m.SftpTransferring(name), func(ctx context.Context, c *sftp.Client) error {
		var last time.Time
		progress := func(done, total int64) {
			if done != total && time.Since(last) < 100*time.Millisecond {
				return
			}
			last = time.Now()
			status := m.SftpProgressBytes(name, strconv.FormatInt(done, 10), strconv.FormatInt(total, 10))
			a.post(func() {
				if t.files == b && b.cancel != nil {
					b.status = status
				}
			})
		}
		if job.download {
			return sshx.DownloadFile(ctx, c, job.source, job.destination, job.replace, progress)
		}
		return sshx.UploadFile(ctx, c, job.source, job.destination, job.replace, progress)
	}, func(err error) {
		if errors.Is(err, fs.ErrExist) {
			b.conflict = true
			b.err = ""
			return
		}
		if err != nil {
			b.queue = nil
			return
		}
		b.queue = b.queue[1:]
		a.nextTransfer(t)
	})
}

const maxEditSize = 2 << 20

func readEditFile(m locales.Messages, c *sftp.Client, file string) (string, fs.FileMode, error) {
	info, err := c.Lstat(file)
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxEditSize {
		return "", 0, errors.New(m.SftpErrRegularText())
	}
	f, err := c.Open(file)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxEditSize+1))
	if err != nil {
		return "", 0, err
	}
	if len(data) > maxEditSize || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", 0, errors.New(m.SftpErrUTF8Text())
	}
	return string(data), info.Mode(), nil
}

func (a *app) editRemote(t *tab) {
	b := t.files
	m := a.msg(nil)
	file := path.Join(b.remote.dir, b.remote.selected)
	var text string
	a.fileJob(t, m.SftpOpening(file), func(_ context.Context, c *sftp.Client) error {
		var err error
		text, _, err = readEditFile(m, c, file)
		return err
	}, func(err error) {
		if err != nil {
			return
		}
		buffer := editor.NewBuffer(text)
		buffer.SetLanguage(editor.LanguageForText(file, text))
		b.edit = &remoteEdit{path: file, original: text, state: editor.State{Buffer: buffer}}
	})
}

func (a *app) saveRemote(t *tab) {
	b := t.files
	e := b.edit
	m := a.msg(nil)
	var src bytes.Buffer
	if _, err := e.state.Buffer.WriteTo(&src); err != nil {
		b.err = err.Error()
		return
	}
	text := src.String()
	if len(text) > maxEditSize {
		b.err = m.SftpErrTooLarge()
		return
	}
	a.fileJob(t, m.SftpSaving(e.path), func(ctx context.Context, c *sftp.Client) error {
		current, mode, err := readEditFile(m, c, e.path)
		if err != nil {
			return err
		}
		if current != e.original {
			return errors.New(m.SftpErrChangedRemote())
		}
		return sshx.WriteRemote(ctx, c, e.path, strings.NewReader(text), int64(len(text)), mode, true, nil)
	}, func(err error) {
		if err == nil {
			e.original = text
			b.status = m.SftpSaved()
		}
	})
}

func (a *app) filesView(c *ui.Context, t *tab) {
	b := t.files
	th := c.Theme()
	p := palette(th)
	m := a.msg(c)

	ui.Column(c.Key("files")).Grow(1).Background(p.canvas).Children(func() {
		if b.err != "" {
			ui.Row(c).Padding(8, 14).Background(th.Danger.Alpha(0.11)).Children(func() {
				ui.Text(c, b.err).FontSize(12).TextColor(th.Danger)
			})
			ui.Divider(c)
		}
		if e := b.edit; e != nil {
			if ui.AlertDialog(c, &e.discard, m.SftpDiscardTitle(), e.path, m.SftpKeepEditing(), m.SftpDiscard()) == 1 {
				b.edit = nil
				b.err = ""
				return
			}
			ui.Row(c).Padding(8, 14).Gap(8).AlignItems(ui.Center).Background(th.Background).Children(func() {
				glyph(c, "doc.text", iconFile, 14, th.Accent)
				ui.Text(c, e.path).Font("monospace").FontSize(12.5).FontWeight(500).Grow(1).SingleLine()
				if b.cancel == nil && b.status != "" {
					pill(c, b.status, th.Success.Alpha(0.15), th.Success)
				}
				ui.Button(c, m.SftpCloseEditor()).Disabled(b.cancel != nil).OnClick(func() {
					var content bytes.Buffer
					e.state.Buffer.WriteTo(&content)
					if content.String() != e.original {
						e.discard = true
					} else {
						b.edit = nil
					}
				})
				ui.PrimaryButton(c, m.SftpSaveFile()).Disabled(b.cancel != nil).OnClick(func() { a.saveRemote(t) })
			})
			ui.Divider(c)
			editor.View(c, &e.state).Grow(1)
			return
		}
		if b.conflict {
			ui.Row(c).Padding(10, 14).Gap(10).AlignItems(ui.Center).Background(th.Warning.Alpha(0.12)).Children(func() {
				ui.Text(c, m.SftpConflict(b.queue[0].destination)).FontSize(12.5).FontWeight(500).Grow(1).SingleLine()
				ui.Button(c, m.SftpReplace()).OnClick(func() { b.conflict = false; b.queue[0].replace = true; a.nextTransfer(t) })
				ui.Button(c, m.SftpSkip()).OnClick(func() { b.conflict = false; b.queue = b.queue[1:]; a.nextTransfer(t) })
				ui.Button(c, m.SftpCancelTransfer()).OnClick(func() { b.conflict = false; b.queue = nil })
			})
			ui.Divider(c)
		}
		busy := b.cancel != nil || b.conflict
		ui.Row(c).Grow(1).AlignItems(ui.Stretch).Children(func() {
			a.filePaneView(c, t, false, busy)
			ui.Divider(c)
			a.filePaneView(c, t, true, busy)
		})
		ui.Divider(c)
		ui.Row(c.Key("sftpFooter")).Padding(8, 14).Gap(8).AlignItems(ui.Center).Background(th.Background).Children(func() {
			ui.Button(c, m.SftpUpload()).Disabled(busy || b.local.selected == "").OnClick(func() { a.queueUploads(t, []string{filepath.Join(b.local.dir, b.local.selected)}) })
			ui.Button(c, m.SftpDownload()).Disabled(busy || b.remote.selected == "").OnClick(func() {
				b.queue = []fileTask{{source: path.Join(b.remote.dir, b.remote.selected), destination: filepath.Join(b.local.dir, b.remote.selected), download: true}}
				a.nextTransfer(t)
			})
			ui.Button(c, m.SftpEditRemote()).Disabled(busy || b.remote.selected == "").OnClick(func() { a.editRemote(t) })
			ui.Button(c, m.CommonRefresh()).Disabled(busy).OnClick(func() { a.listFiles(t, b.local.dir, b.remote.dir) })
			ui.Spacer(c)
			if b.cancel != nil {
				ui.Spinner(c)
				ui.Text(c, b.status).FontSize(12).TextColor(th.TextMuted).SingleLine()
				ui.Button(c, m.SftpCancelOp()).OnClick(b.cancel)
			} else if b.status != "" {
				ui.Text(c, b.status).FontSize(12).TextColor(th.TextMuted).SingleLine()
			}
		})
	})
}

func (a *app) filePaneView(c *ui.Context, t *tab, remote, busy bool) {
	b := t.files
	th := c.Theme()
	pal := palette(th)
	m := a.msg(c)
	p := &b.local
	paneKey := "Local"
	label := m.SftpLocal()
	badgeBg, badgeFg := th.Surface, th.TextMuted
	join := filepath.Join
	parent := filepath.Dir
	if remote {
		p = &b.remote
		paneKey = "Remote"
		label = m.SftpRemote()
		badgeBg, badgeFg = pal.accentSoft, th.Accent
		join = path.Join
		parent = path.Dir
	}
	navigate := func(dir string) {
		if busy {
			return
		}
		if remote {
			a.listFiles(t, b.local.dir, dir)
		} else {
			a.listFiles(t, dir, b.remote.dir)
		}
	}
	pane := ui.Column(c.Key(paneKey)).Grow(1).Basis(0)
	if remote {
		if files := pane.DroppedFiles(); len(files) > 0 {
			a.droppedFiles(t, files)
		}
	}
	pane.Children(func() {
		ui.Row(c).Padding(8, 12).Gap(8).AlignItems(ui.Center).Background(th.Background).Children(func() {
			pill(c, strings.ToUpper(label), badgeBg, badgeFg)
			ui.TextInput(c, &p.input).Label(m.SftpDirLabel(label)).Grow(1).OnSubmit(func() {
				dir := p.input
				if remote && !path.IsAbs(dir) || !remote && !filepath.IsAbs(dir) {
					dir = join(p.dir, dir)
				}
				navigate(dir)
			})
			ui.Button(c, "↑").Label(m.SftpParentDirLabel(label)).Disabled(busy).OnClick(func() { navigate(parent(p.dir)) })
		})
		ui.Divider(c)
		ui.Scroll(c).Grow(1).Padding(6, 8).Children(func() {
			ui.Column(c).Gap(2).Children(func() {
				for _, entry := range p.entries {
					caption := entry.name
					if entry.dir {
						caption += "/"
					}
					sel := entry.name == p.selected
					row := ui.ButtonBase(c.Key(entry.name)).Label(label+" "+caption).Justify(ui.Start).Padding(6, 10).Gap(8).Radius(6).AlignItems(ui.Center).Disabled(busy)
					switch {
					case sel:
						row.Background(pal.accentSoft)
					case row.Hovered():
						row.Background(pal.hover)
					}
					row.Children(func() {
						if entry.dir {
							glyph(c, "folder", iconFolder, 14, th.Accent)
						} else {
							icCol := th.TextMuted
							if sel {
								icCol = th.Accent
							}
							glyph(c, "doc.text", iconFile, 14, icCol)
						}
						txtCol := th.Text
						weight := 400
						if sel {
							txtCol = th.Accent
							weight = 500
						}
						ui.Text(c, caption).FontSize(12.5).FontWeight(weight).TextColor(txtCol).SingleLine()
					})
					row.OnClick(func() {
						if entry.dir {
							navigate(join(p.dir, entry.name))
						} else {
							p.selected = entry.name
						}
					})
				}
			})
		})
	})
}
