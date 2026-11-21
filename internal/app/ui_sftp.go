package app

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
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

type sftpSortField int

const (
	sftpSortName sftpSortField = iota
	sftpSortSize
	sftpSortModTime
)

type sftpOpKind int

const (
	sftpOpNone sftpOpKind = iota
	sftpOpNewFolder
	sftpOpNewFile
	sftpOpRename
	sftpOpChmod
	sftpOpDelete
)

type fileEntry struct {
	name    string
	dir     bool
	symlink bool
	size    int64
	mode    fs.FileMode
	modTime time.Time
}

type filePane struct {
	dir, input, selected string
	filter               string
	hideHidden           bool
	sortBy               sftpSortField
	sortDesc             bool
	selecting            bool
	checked              map[string]bool
	entries              []fileEntry
}

type fileTask struct {
	source, destination string
	download, replace   bool
	size                int64
}

type remoteEdit struct {
	path, original string
	state          editor.State
	discard        bool
}

type sftpDialog struct {
	open            bool
	kind            sftpOpKind
	remote          bool
	targets         []fileEntry
	name            string
	openAfterCreate bool
	mode            fs.FileMode
	octal           string
	err             string
}

type fileBrowser struct {
	visible        bool
	local, remote  filePane
	err, status    string
	cancel         context.CancelFunc
	queue          []fileTask
	queueTotal     int
	queueDone      int
	itemDone       int64
	itemTotal      int64
	replaceAll     bool
	skipAll        bool
	pending        []string
	conflict       bool
	edit           *remoteEdit
	dialog         *sftpDialog
	postListStatus string
	mobilePane     int // 0 = Local, 1 = Remote on compact viewports
}

func (a *app) canSFTP(t *tab) bool {
	return t != nil && t.state == tabConnected && (t.sess != nil || a.sftpRunFn != nil)
}

func (a *app) openFiles() {
	if a.active < 0 || a.active >= len(a.tabs) {
		return
	}
	t := a.tabs[a.active]
	if !a.canSFTP(t) {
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
	if b == nil || b.cancel != nil || !a.canSFTP(t) {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	b.err = ""
	b.status = status
	session := t.sess
	runFn := a.sftpRunFn
	go func() {
		var err error
		if session != nil {
			err = session.WithSFTP(ctx, func(c *sftp.Client) error { return work(ctx, c) })
		} else if runFn != nil {
			err = runFn(ctx, func(c *sftp.Client) error { return work(ctx, c) })
		} else {
			err = errors.New("SFTP session unavailable")
		}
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

func sortFileEntries(list []fileEntry, by sftpSortField, desc bool) {
	slices.SortFunc(list, func(x, y fileEntry) int {
		if x.dir != y.dir {
			if x.dir {
				return -1
			}
			return 1
		}
		var order int
		switch by {
		case sftpSortSize:
			order = cmp.Compare(x.size, y.size)
		case sftpSortModTime:
			order = x.modTime.Compare(y.modTime)
		}
		if order == 0 {
			order = cmp.Compare(strings.ToLower(x.name), strings.ToLower(y.name))
		}
		if order == 0 {
			order = cmp.Compare(x.name, y.name)
		}
		if desc {
			return -order
		}
		return order
	})
}

func (p *filePane) visibleEntries() []fileEntry {
	q := strings.ToLower(strings.TrimSpace(p.filter))
	out := make([]fileEntry, 0, len(p.entries))
	for _, entry := range p.entries {
		if p.hideHidden && strings.HasPrefix(entry.name, ".") {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(entry.name), q) {
			continue
		}
		out = append(out, entry)
	}
	sortFileEntries(out, p.sortBy, p.sortDesc)
	return out
}

func (p *filePane) entryByName(name string) (fileEntry, bool) {
	if name == "" {
		return fileEntry{}, false
	}
	i := slices.IndexFunc(p.entries, func(e fileEntry) bool { return e.name == name })
	if i < 0 {
		return fileEntry{}, false
	}
	return p.entries[i], true
}

func (p *filePane) activeEntries() []fileEntry {
	if p.selecting && len(p.checked) > 0 {
		var out []fileEntry
		for _, entry := range p.entries {
			if p.checked[entry.name] {
				out = append(out, entry)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	if e, ok := p.entryByName(p.selected); ok {
		return []fileEntry{e}
	}
	return nil
}

func (p *filePane) checkedCount() int {
	n := 0
	for _, v := range p.checked {
		if v {
			n++
		}
	}
	return n
}

func (p *filePane) clearSelection() {
	p.selected = ""
	clear(p.checked)
}

func (a *app) listFiles(t *tab, localDir, remoteDir string) {
	b := t.files
	var localEntries, remoteEntries []fileEntry
	var resolvedLocal, resolvedRemote string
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
		resolvedLocal = localDir
		for _, r := range rows {
			info, infoErr := r.Info()
			entry := fileEntry{name: r.Name(), dir: r.IsDir(), symlink: r.Type()&fs.ModeSymlink != 0}
			if infoErr == nil {
				entry.size = info.Size()
				entry.mode = info.Mode()
				entry.modTime = info.ModTime()
			}
			localEntries = append(localEntries, entry)
		}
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
		resolvedRemote = remoteDir
		for _, r := range items {
			n := r.Name()
			if !filepath.IsLocal(n) || filepath.Base(n) != n || n == "." {
				continue
			}
			remoteEntries = append(remoteEntries, fileEntry{
				name:    n,
				dir:     r.IsDir(),
				symlink: r.Mode()&fs.ModeSymlink != 0,
				size:    r.Size(),
				mode:    r.Mode(),
				modTime: r.ModTime(),
			})
		}
		return nil
	}, func(err error) {
		if err != nil {
			b.pending = nil
			b.postListStatus = ""
			return
		}
		if b.local.dir != resolvedLocal {
			b.local.clearSelection()
		}
		if b.remote.dir != resolvedRemote {
			b.remote.clearSelection()
		}
		b.local.dir, b.local.input, b.local.entries = resolvedLocal, resolvedLocal, localEntries
		b.remote.dir, b.remote.input, b.remote.entries = resolvedRemote, resolvedRemote, remoteEntries
		if _, ok := b.local.entryByName(b.local.selected); !ok {
			b.local.selected = ""
		}
		if _, ok := b.remote.entryByName(b.remote.selected); !ok {
			b.remote.selected = ""
		}
		if b.postListStatus != "" {
			b.status = b.postListStatus
			b.postListStatus = ""
		}
		if len(b.pending) > 0 {
			paths := b.pending
			b.pending = nil
			a.queueUploads(t, paths)
		}
	})
}

func (a *app) droppedFiles(t *tab, paths []string) bool {
	if len(paths) == 0 || !a.canSFTP(t) {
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

func (a *app) resetTransferProgress(b *fileBrowser) {
	b.queue = nil
	b.queueTotal = 0
	b.queueDone = 0
	b.itemDone = 0
	b.itemTotal = 0
	b.replaceAll = false
	b.skipAll = false
	b.conflict = false
}

func (a *app) queueUploads(t *tab, paths []string) {
	b := t.files
	if len(paths) == 0 {
		return
	}
	hasDir := false
	for _, src := range paths {
		if info, err := os.Stat(src); err == nil && info.IsDir() {
			hasDir = true
			break
		}
	}
	if !hasDir {
		for _, src := range paths {
			var size int64
			if info, err := os.Stat(src); err == nil {
				size = info.Size()
			}
			b.queue = append(b.queue, fileTask{
				source:      src,
				destination: path.Join(b.remote.dir, filepath.Base(src)),
				size:        size,
			})
		}
		b.queueTotal += len(paths)
		a.nextTransfer(t)
		return
	}

	m := a.msg(nil)
	remoteDir := b.remote.dir
	var planned []fileTask
	a.fileJob(t, m.SftpPlanning(filepath.Base(paths[0])), func(ctx context.Context, c *sftp.Client) error {
		for _, src := range paths {
			if err := ctx.Err(); err != nil {
				return err
			}
			dirs, files, err := sshx.PlanUpload(src, path.Join(remoteDir, filepath.Base(src)))
			if err != nil {
				return err
			}
			for _, d := range dirs {
				if err := c.MkdirAll(d); err != nil {
					return err
				}
			}
			for _, item := range files {
				planned = append(planned, fileTask{
					source:      item.Source,
					destination: item.Destination,
					size:        item.Size,
				})
			}
		}
		return nil
	}, func(err error) {
		if err != nil {
			return
		}
		if len(planned) == 0 {
			a.listFiles(t, b.local.dir, b.remote.dir)
			return
		}
		b.queue = append(b.queue, planned...)
		b.queueTotal += len(planned)
		a.nextTransfer(t)
	})
}

func (a *app) queueDownloads(t *tab, entries []fileEntry) {
	b := t.files
	if len(entries) == 0 {
		return
	}
	hasDir := slices.ContainsFunc(entries, func(e fileEntry) bool { return e.dir })
	if !hasDir {
		for _, entry := range entries {
			b.queue = append(b.queue, fileTask{
				source:      path.Join(b.remote.dir, entry.name),
				destination: filepath.Join(b.local.dir, entry.name),
				download:    true,
				size:        entry.size,
			})
		}
		b.queueTotal += len(entries)
		a.nextTransfer(t)
		return
	}

	m := a.msg(nil)
	remoteDir, localDir := b.remote.dir, b.local.dir
	var planned []fileTask
	a.fileJob(t, m.SftpPlanning(entries[0].name), func(ctx context.Context, c *sftp.Client) error {
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			dirs, files, err := sshx.PlanDownload(ctx, c, path.Join(remoteDir, entry.name), filepath.Join(localDir, entry.name))
			if err != nil {
				return err
			}
			for _, d := range dirs {
				if err := os.MkdirAll(d, 0755); err != nil {
					return err
				}
			}
			for _, item := range files {
				planned = append(planned, fileTask{
					source:      item.Source,
					destination: item.Destination,
					download:    true,
					size:        item.Size,
				})
			}
		}
		return nil
	}, func(err error) {
		if err != nil {
			return
		}
		if len(planned) == 0 {
			a.listFiles(t, b.local.dir, b.remote.dir)
			return
		}
		b.queue = append(b.queue, planned...)
		b.queueTotal += len(planned)
		a.nextTransfer(t)
	})
}

func (a *app) nextTransfer(t *tab) {
	b := t.files
	m := a.msg(nil)
	if len(b.queue) == 0 {
		done := b.queueDone
		a.resetTransferProgress(b)
		if done > 0 {
			b.postListStatus = m.SftpTransferDone(done)
		}
		a.listFiles(t, b.local.dir, b.remote.dir)
		return
	}
	if b.replaceAll {
		b.queue[0].replace = true
	}
	job := b.queue[0]
	name := filepath.Base(job.source)
	if job.download {
		name = path.Base(job.source)
	}
	currentIdx := b.queueDone + 1
	totalItems := max(b.queueTotal, currentIdx)
	b.itemDone = 0
	b.itemTotal = job.size
	a.fileJob(t, m.SftpTransferring(name), func(ctx context.Context, c *sftp.Client) error {
		var last time.Time
		progress := func(done, total int64) {
			if done != total && time.Since(last) < 100*time.Millisecond {
				return
			}
			last = time.Now()
			pct := 100
			if total > 0 {
				pct = int(min(100, done*100/total))
			}
			var status string
			if totalItems > 1 {
				status = m.SftpQueueProgress(currentIdx, totalItems, name, formatFileSize(done), formatFileSize(total), pct)
			} else {
				status = m.SftpProgressBytes(name, strconv.FormatInt(done, 10), strconv.FormatInt(total, 10))
			}
			a.post(func() {
				if t.files == b && b.cancel != nil {
					b.itemDone, b.itemTotal = done, total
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
			if b.skipAll {
				b.err = ""
				b.queue = b.queue[1:]
				a.nextTransfer(t)
				return
			}
			b.conflict = true
			b.err = ""
			return
		}
		if err != nil {
			a.resetTransferProgress(b)
			return
		}
		b.queueDone++
		b.queue = b.queue[1:]
		a.nextTransfer(t)
	})
}

func validEntryName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\")
}

func parseOctalMode(raw string) (fs.FileMode, bool) {
	s := strings.TrimSpace(raw)
	if len(s) < 3 || len(s) > 4 {
		return 0, false
	}
	v, err := strconv.ParseUint(s, 8, 32)
	if err != nil || v > 0o777 {
		return 0, false
	}
	return fs.FileMode(v), true
}

func formatFileSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	case n < 1<<30:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	default:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	}
}

func formatPerm(m fs.FileMode) string {
	return fmt.Sprintf("%04o", m.Perm())
}

func formatModTime(ts time.Time) string {
	if ts.IsZero() {
		return ""
	}
	local := ts.Local()
	if local.Year() == time.Now().Year() {
		return local.Format("01-02 15:04")
	}
	return local.Format("2006-01-02")
}

func (a *app) openNewFolderDialog(t *tab, remote bool) {
	b := t.files
	if b == nil {
		return
	}
	b.dialog = &sftpDialog{open: true, kind: sftpOpNewFolder, remote: remote}
}

func (a *app) openNewFileDialog(t *tab, remote bool) {
	b := t.files
	if b == nil {
		return
	}
	b.dialog = &sftpDialog{open: true, kind: sftpOpNewFile, remote: remote, openAfterCreate: remote}
}

func (a *app) openRenameDialog(t *tab, remote bool, entry fileEntry) {
	b := t.files
	if b == nil {
		return
	}
	b.dialog = &sftpDialog{open: true, kind: sftpOpRename, remote: remote, targets: []fileEntry{entry}, name: entry.name}
}

func (a *app) openChmodDialog(t *tab, remote bool, entry fileEntry) {
	b := t.files
	if b == nil {
		return
	}
	mode := entry.mode.Perm()
	if mode == 0 {
		if entry.dir {
			mode = 0755
		} else {
			mode = 0644
		}
	}
	b.dialog = &sftpDialog{
		open:    true,
		kind:    sftpOpChmod,
		remote:  remote,
		targets: []fileEntry{entry},
		mode:    mode,
		octal:   formatPerm(mode),
	}
}

func (a *app) openDeleteDialog(t *tab, remote bool, entries []fileEntry) {
	b := t.files
	if b == nil || len(entries) == 0 {
		return
	}
	b.dialog = &sftpDialog{open: true, kind: sftpOpDelete, remote: remote, targets: slices.Clone(entries)}
}

func (a *app) submitSFTPDialog(t *tab) {
	b := t.files
	if b == nil || b.dialog == nil {
		return
	}
	d := b.dialog
	m := a.msg(nil)
	switch d.kind {
	case sftpOpNewFolder:
		name := strings.TrimSpace(d.name)
		if !validEntryName(name) {
			d.err = m.SftpErrInvalidName()
			return
		}
		if !d.remote {
			target := filepath.Join(b.local.dir, name)
			if err := os.Mkdir(target, 0755); err != nil {
				if errors.Is(err, fs.ErrExist) {
					d.err = m.SftpErrAlreadyExists()
				} else {
					d.err = err.Error()
				}
				return
			}
			b.dialog = nil
			a.listFiles(t, b.local.dir, b.remote.dir)
			return
		}
		remoteTarget := path.Join(b.remote.dir, name)
		b.dialog = nil
		a.fileJob(t, m.SftpCreating(name), func(_ context.Context, c *sftp.Client) error {
			if _, err := c.Lstat(remoteTarget); err == nil {
				return fs.ErrExist
			}
			return c.Mkdir(remoteTarget)
		}, func(err error) {
			if err == nil {
				a.listFiles(t, b.local.dir, b.remote.dir)
			}
		})

	case sftpOpNewFile:
		name := strings.TrimSpace(d.name)
		if !validEntryName(name) {
			d.err = m.SftpErrInvalidName()
			return
		}
		if !d.remote {
			target := filepath.Join(b.local.dir, name)
			f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
			if err != nil {
				if errors.Is(err, fs.ErrExist) {
					d.err = m.SftpErrAlreadyExists()
				} else {
					d.err = err.Error()
				}
				return
			}
			_ = f.Close()
			b.dialog = nil
			b.local.selected = name
			a.listFiles(t, b.local.dir, b.remote.dir)
			return
		}
		remoteTarget := path.Join(b.remote.dir, name)
		openEditor := d.openAfterCreate
		b.dialog = nil
		a.fileJob(t, m.SftpCreating(name), func(ctx context.Context, c *sftp.Client) error {
			return sshx.CreateEmptyRemote(ctx, c, remoteTarget)
		}, func(err error) {
			if err != nil {
				return
			}
			b.remote.selected = name
			if openEditor {
				buffer := editor.NewBuffer("")
				buffer.SetLanguage(editor.LanguageForText(remoteTarget, ""))
				b.edit = &remoteEdit{path: remoteTarget, original: "", state: editor.State{Buffer: buffer}}
			}
			a.listFiles(t, b.local.dir, b.remote.dir)
		})

	case sftpOpRename:
		if len(d.targets) == 0 {
			b.dialog = nil
			return
		}
		oldName := d.targets[0].name
		newName := strings.TrimSpace(d.name)
		if !validEntryName(newName) {
			d.err = m.SftpErrInvalidName()
			return
		}
		if newName == oldName {
			b.dialog = nil
			return
		}
		if !d.remote {
			oldPath := filepath.Join(b.local.dir, oldName)
			newPath := filepath.Join(b.local.dir, newName)
			if _, err := os.Lstat(newPath); err == nil {
				d.err = m.SftpErrAlreadyExists()
				return
			}
			if err := os.Rename(oldPath, newPath); err != nil {
				d.err = err.Error()
				return
			}
			b.local.selected = newName
			b.dialog = nil
			a.listFiles(t, b.local.dir, b.remote.dir)
			return
		}
		oldPath := path.Join(b.remote.dir, oldName)
		newPath := path.Join(b.remote.dir, newName)
		b.dialog = nil
		a.fileJob(t, m.SftpRenaming(oldName), func(_ context.Context, c *sftp.Client) error {
			return sshx.RenameRemote(c, oldPath, newPath)
		}, func(err error) {
			if err == nil {
				b.remote.selected = newName
				a.listFiles(t, b.local.dir, b.remote.dir)
			}
		})

	case sftpOpChmod:
		if len(d.targets) == 0 {
			b.dialog = nil
			return
		}
		perm, ok := parseOctalMode(d.octal)
		if !ok {
			d.err = m.SftpChmodErrOctal()
			return
		}
		targetName := d.targets[0].name
		modeStr := formatPerm(perm)
		if !d.remote {
			if err := os.Chmod(filepath.Join(b.local.dir, targetName), perm); err != nil {
				d.err = err.Error()
				return
			}
			b.dialog = nil
			b.postListStatus = m.SftpPermsUpdated(modeStr)
			a.listFiles(t, b.local.dir, b.remote.dir)
			return
		}
		remoteTarget := path.Join(b.remote.dir, targetName)
		b.dialog = nil
		a.fileJob(t, m.SftpUpdatingPerms(targetName), func(_ context.Context, c *sftp.Client) error {
			return sshx.ChmodRemote(c, remoteTarget, perm)
		}, func(err error) {
			if err == nil {
				b.postListStatus = m.SftpPermsUpdated(modeStr)
				a.listFiles(t, b.local.dir, b.remote.dir)
			}
		})

	case sftpOpDelete:
		targets := slices.Clone(d.targets)
		if len(targets) == 0 {
			b.dialog = nil
			return
		}
		if !d.remote {
			for _, entry := range targets {
				if err := os.RemoveAll(filepath.Join(b.local.dir, entry.name)); err != nil {
					d.err = err.Error()
					return
				}
			}
			b.local.clearSelection()
			b.dialog = nil
			b.postListStatus = m.SftpDeletedToast(len(targets))
			a.listFiles(t, b.local.dir, b.remote.dir)
			return
		}
		remoteDir := b.remote.dir
		b.dialog = nil
		a.fileJob(t, m.SftpDeleting(targets[0].name), func(ctx context.Context, c *sftp.Client) error {
			for _, entry := range targets {
				if err := sshx.RemoveAllRemote(ctx, c, path.Join(remoteDir, entry.name)); err != nil {
					return err
				}
			}
			return nil
		}, func(err error) {
			if err == nil {
				b.remote.clearSelection()
				b.postListStatus = m.SftpDeletedToast(len(targets))
				a.listFiles(t, b.local.dir, b.remote.dir)
			}
		})
	}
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
	a.editRemoteFile(t, b.remote.selected)
}

func (a *app) editRemoteFile(t *tab, name string) {
	b := t.files
	if b == nil || name == "" {
		return
	}
	m := a.msg(nil)
	file := path.Join(b.remote.dir, name)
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
			ui.Row(c).Padding(8, 14).Gap(8).AlignItems(ui.Center).Background(th.Danger.Alpha(0.11)).Children(func() {
				ui.Text(c, b.err).FontSize(12).TextColor(th.Danger).Grow(1)
				ghostIconButton(c, "dismissSftpErr", m.CommonClose(), m.CommonClose(), "xmark", iconClose, false, th.Danger, func() {
					b.err = ""
				})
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
		if b.conflict && len(b.queue) > 0 {
			ui.Row(c).Padding(10, 14).Gap(8).AlignItems(ui.Center).Background(th.Warning.Alpha(0.12)).Children(func() {
				ui.Text(c, m.SftpConflict(b.queue[0].destination)).FontSize(12.5).FontWeight(500).Grow(1).SingleLine()
				ui.Button(c, m.SftpReplace()).OnClick(func() { b.conflict = false; b.queue[0].replace = true; a.nextTransfer(t) })
				if len(b.queue) > 1 {
					ui.Button(c, m.SftpReplaceAll()).OnClick(func() { b.conflict = false; b.replaceAll = true; b.queue[0].replace = true; a.nextTransfer(t) })
				}
				ui.Button(c, m.SftpSkip()).OnClick(func() { b.conflict = false; b.queue = b.queue[1:]; a.nextTransfer(t) })
				if len(b.queue) > 1 {
					ui.Button(c, m.SftpSkipAll()).OnClick(func() { b.conflict = false; b.skipAll = true; b.queue = b.queue[1:]; a.nextTransfer(t) })
				}
				ui.Button(c, m.SftpCancelTransfer()).OnClick(func() { a.resetTransferProgress(b) })
			})
			ui.Divider(c)
		}
		busy := b.cancel != nil || b.conflict
		compact := isCompact(c)
		if compact {
			ui.Row(c.Key("sftpMobileSwitch")).Padding(6, 10).Background(th.Background).Children(func() {
				ui.Segmented(c.Key("sftpMobilePane"), &b.mobilePane, m.SftpLocal(), m.SftpRemote()).Grow(1)
			})
			ui.Divider(c)
			ui.Row(c).Grow(1).AlignItems(ui.Stretch).Children(func() {
				a.filePaneView(c, t, b.mobilePane == 1, busy)
			})
		} else {
			ui.Row(c).Grow(1).AlignItems(ui.Stretch).Children(func() {
				a.filePaneView(c, t, false, busy)
				ui.Divider(c)
				a.filePaneView(c, t, true, busy)
			})
		}
		ui.Divider(c)

		localSelection := b.local.activeEntries()
		remoteSelection := b.remote.activeEntries()
		canEditRemote := len(remoteSelection) == 1 && !remoteSelection[0].dir

		ui.Row(c.Key("sftpFooter")).Padding(8, 12).Gap(8).Wrap().AlignItems(ui.Center).Background(th.Background).Children(func() {
			ui.Button(c, m.SftpUpload()).Disabled(busy || len(localSelection) == 0).OnClick(func() {
				paths := make([]string, 0, len(localSelection))
				for _, entry := range localSelection {
					paths = append(paths, filepath.Join(b.local.dir, entry.name))
				}
				a.queueUploads(t, paths)
			})
			ui.Button(c, m.SftpDownload()).Disabled(busy || len(remoteSelection) == 0).OnClick(func() {
				a.queueDownloads(t, remoteSelection)
			})
			ui.Button(c, m.SftpEditRemote()).Disabled(busy || !canEditRemote).OnClick(func() {
				a.editRemoteFile(t, remoteSelection[0].name)
			})
			ui.Button(c, m.CommonRefresh()).Disabled(busy).OnClick(func() { a.listFiles(t, b.local.dir, b.remote.dir) })
			ui.Spacer(c)
			if b.cancel != nil {
				ui.Spinner(c)
				if b.itemTotal > 0 {
					ratio := float32(b.itemDone) / float32(b.itemTotal)
					if ratio > 1 {
						ratio = 1
					}
					if ratio < 0 {
						ratio = 0
					}
					ui.Box(c).Width(84).Height(6).Radius(3).Background(th.Surface).Children(func() {
						ui.Box(c).Width(84 * ratio).Height(6).Radius(3).Background(th.Accent)
					})
				}
				ui.Text(c, b.status).FontSize(12).TextColor(th.TextMuted).SingleLine()
				ui.Button(c, m.SftpCancelOp()).OnClick(b.cancel)
			} else if b.status != "" {
				ui.Text(c, b.status).FontSize(12).TextColor(th.TextMuted).SingleLine()
			}
		})
	})

	a.sftpDialogView(c, t)
}

func (a *app) filePaneView(c *ui.Context, t *tab, remote, busy bool) {
	b := t.files
	th := c.Theme()
	pal := palette(th)
	m := a.msg(c)
	services := c.Services()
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
	copyFullPath := func(entry fileEntry) {
		services.WriteClipboard(join(p.dir, entry.name))
		b.status = m.SftpPathCopied()
	}

	activeEntries := p.activeEntries()
	visible := p.visibleEntries()

	pane := ui.Column(c.Key(paneKey)).Grow(1).Basis(0)
	if remote {
		if files := pane.DroppedFiles(); len(files) > 0 {
			a.droppedFiles(t, files)
		}
	}
	pane.Children(func() {
		// Row 1: Pane badge, path bar, parent button, quick actions
		ui.Row(c).Padding(8, 10).Gap(6).AlignItems(ui.Center).Background(th.Background).Children(func() {
			pill(c, strings.ToUpper(label), badgeBg, badgeFg)
			ui.TextInput(c.Key("dirInput"), &p.input).Label(m.SftpDirLabel(label)).Grow(1).OnSubmit(func() {
				dir := p.input
				if remote && !path.IsAbs(dir) || !remote && !filepath.IsAbs(dir) {
					dir = join(p.dir, dir)
				}
				navigate(dir)
			})
			ui.Button(c.Key("upBtn"), "↑").Label(m.SftpParentDirLabel(label)).Disabled(busy).OnClick(func() { navigate(parent(p.dir)) })
		})

		// Row 2: Filter, sort, hidden toggle, multi-select, and file operations bar
		toolbar := ui.Row(c).Padding(0, 10, 7, 10).Gap(5).AlignItems(ui.Center).Background(th.Background)
		if isCompact(c) {
			toolbar.Wrap()
		}
		toolbar.Children(func() {
			search := ui.SearchField(c.Key("filter"), &p.filter).Placeholder(m.SftpFilterPlaceholder()).Grow(1)
			if isCompact(c) {
				search.MinWidth(130)
			}

			// New folder & new file
			ghostIconButton(c, "newFolder", m.SftpNewFolderTitle(label), m.SftpNewFolder(), "folder.badge.plus", iconFolderPlus, false, th.TextMuted, func() {
				if !busy {
					a.openNewFolderDialog(t, remote)
				}
			})
			ghostIconButton(c, "newFile", m.SftpNewFileTitle(label), m.SftpNewFile(), "doc.badge.plus", iconFilePlus, false, th.TextMuted, func() {
				if !busy {
					a.openNewFileDialog(t, remote)
				}
			})

			// Rename, Permissions, Delete for active selection
			if len(activeEntries) == 1 {
				target := activeEntries[0]
				ghostIconButton(c, "rename", label+" "+m.SftpRename(), m.SftpRename(), "pencil", iconEdit, false, th.TextMuted, func() {
					if !busy {
						a.openRenameDialog(t, remote, target)
					}
				})
				ghostIconButton(c, "chmod", label+" "+m.SftpPermissions(), m.SftpPermissions(), "lock", iconLock, false, th.TextMuted, func() {
					if !busy {
						a.openChmodDialog(t, remote, target)
					}
				})
			}
			if len(activeEntries) > 0 {
				ghostIconButton(c, "delete", label+" "+m.CommonDelete(), m.CommonDelete(), "trash", iconTrash, false, th.Danger, func() {
					if !busy {
						a.openDeleteDialog(t, remote, activeEntries)
					}
				})
			}

			// Toggle hidden files
			hideTip := m.SftpHideHiddenTip()
			hideSF, hideSVG := "eye", iconEye
			if p.hideHidden {
				hideTip = m.SftpShowHiddenTip()
				hideSF, hideSVG = "eye.slash", iconEyeOff
			}
			ghostIconButton(c, "hidden", label+" "+hideTip, hideTip, hideSF, hideSVG, !p.hideHidden, ui.Transparent, func() {
				p.hideHidden = !p.hideHidden
			})

			// Sort field cycle
			sortFieldLabel := m.SftpSortName()
			switch p.sortBy {
			case sftpSortSize:
				sortFieldLabel = m.SftpSortSize()
			case sftpSortModTime:
				sortFieldLabel = m.SftpSortModified()
			}
			sortArrow := "↑"
			if p.sortDesc {
				sortArrow = "↓"
			}
			sortBtn := ui.ButtonBase(c.Key("sort")).Label(label+" "+m.SftpSortTip(sortFieldLabel)).Tooltip(m.SftpSortTip(sortFieldLabel)).Height(26).Padding(0, 6).Gap(3).Radius(6).AlignItems(ui.Center)
			if sortBtn.Hovered() {
				sortBtn.Background(pal.hover)
			}
			sortBtn.Children(func() {
				glyph(c, "arrow.up.arrow.down", iconSort, 12, th.TextMuted)
				ui.Text(c, sortFieldLabel+" "+sortArrow).FontSize(11).TextColor(th.TextMuted).SingleLine()
			})
			sortBtn.OnClick(func() {
				if !p.sortDesc {
					p.sortDesc = true
				} else {
					p.sortDesc = false
					p.sortBy = (p.sortBy + 1) % 3
				}
			})

			// Multi-select toggle
			selCaption := m.SftpSelectMode()
			if p.selecting && p.checkedCount() > 0 {
				selCaption = m.SftpSelectedCount(p.checkedCount())
			}
			selBtn := ui.ButtonBase(c.Key("selectMode")).Label(label+" "+m.SftpSelectMode()).Height(26).Padding(0, 7).Gap(4).Radius(6).AlignItems(ui.Center)
			selColor := th.TextMuted
			if p.selecting {
				selBtn.Background(pal.accentSoft)
				selColor = th.Accent
			} else if selBtn.Hovered() {
				selBtn.Background(pal.hover)
			}
			selBtn.Children(func() {
				glyph(c, "checkmark.square", iconCheckSquare, 12, selColor)
				ui.Text(c, selCaption).FontSize(11).FontWeight(500).TextColor(selColor).SingleLine()
			})
			selBtn.OnClick(func() {
				p.selecting = !p.selecting
				if !p.selecting {
					clear(p.checked)
				} else if p.checked == nil {
					p.checked = map[string]bool{}
				}
			})
		})

		ui.Divider(c)

		// Column header strip
		winW, _ := c.Size()
		showModCol := !(winW > 0 && winW < 540)
		ui.Row(c).Padding(4, 16).Gap(8).AlignItems(ui.Center).Background(th.Surface.Alpha(0.55)).Children(func() {
			ui.Text(c, m.SftpColName()).FontSize(10.5).FontWeight(600).TextColor(pal.tertiary).Grow(1).SingleLine()
			ui.Text(c, m.SftpColSize()).FontSize(10.5).FontWeight(600).TextColor(pal.tertiary).Width(62).SingleLine()
			ui.Text(c, m.SftpColPerms()).FontSize(10.5).FontWeight(600).TextColor(pal.tertiary).Width(38).SingleLine()
			if showModCol {
				ui.Text(c, m.SftpColModified()).FontSize(10.5).FontWeight(600).TextColor(pal.tertiary).Width(78).SingleLine()
			}
		})
		ui.Divider(c)

		// File entries list
		ui.Scroll(c).Grow(1).Padding(6, 8).Children(func() {
			ui.Column(c).Gap(2).Children(func() {
				if len(visible) == 0 {
					emptyMsg := m.SftpEmptyDir()
					if strings.TrimSpace(p.filter) != "" {
						emptyMsg = m.SftpNoFilterMatch()
					}
					ui.Text(c, emptyMsg).FontSize(12.5).TextColor(th.TextMuted).Padding(16, 10)
				}
				for _, entry := range visible {
					caption := entry.name
					if entry.dir {
						caption += "/"
					}
					isChecked := p.selecting && p.checked[entry.name]
					sel := entry.name == p.selected || isChecked
					row := ui.ButtonBase(c.Key(entry.name)).Label(label+" "+caption).Justify(ui.Start).Padding(5, 8).Gap(8).Radius(6).AlignItems(ui.Center).Disabled(busy)
					switch {
					case sel:
						row.Background(pal.accentSoft)
					case row.Hovered():
						row.Background(pal.hover)
					}
					row.Children(func() {
						if p.selecting {
							boxBg := th.Surface
							boxBorder := pal.borderStrong
							if isChecked {
								boxBg = th.Accent
								boxBorder = th.Accent
							}
							ui.Box(c).Size(14, 14).Radius(4).Background(boxBg).Border(1, boxBorder).Center().Shrink(0).Children(func() {
								if isChecked {
									ui.Text(c, "✓").FontSize(10).FontWeight(700).TextColor(th.AccentText)
								}
							})
						}
						switch {
						case entry.dir:
							glyph(c, "folder", iconFolder, 14, th.Accent)
						case entry.symlink:
							glyph(c, "link", iconLink, 13, th.TextMuted)
						default:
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
						ui.Text(c, caption).FontSize(12.5).FontWeight(weight).TextColor(txtCol).Grow(1).SingleLine()

						sizeStr := "—"
						if !entry.dir {
							sizeStr = formatFileSize(entry.size)
						}
						ui.Text(c, sizeStr).Font("monospace").FontSize(11).TextColor(th.TextMuted).Width(62).SingleLine()
						ui.Text(c, formatPerm(entry.mode)).Font("monospace").FontSize(11).TextColor(pal.tertiary).Width(38).SingleLine()
						if showModCol {
							ui.Text(c, formatModTime(entry.modTime)).Font("monospace").FontSize(10.5).TextColor(pal.tertiary).Width(78).SingleLine()
						}
					})

					row.ContextMenu(func(menu *ui.Menu) {
						if busy {
							return
						}
						if entry.dir {
							if menu.Item(m.SftpOpenFolder()).Chosen() {
								navigate(join(p.dir, entry.name))
							}
						} else if remote {
							if menu.Item(m.SftpEditRemote()).Chosen() {
								p.selected = entry.name
								a.editRemoteFile(t, entry.name)
							}
						}
						if remote {
							if menu.Item(m.SftpDownload()).Chosen() {
								a.queueDownloads(t, []fileEntry{entry})
							}
						} else {
							if menu.Item(m.SftpUpload()).Chosen() {
								a.queueUploads(t, []string{filepath.Join(b.local.dir, entry.name)})
							}
						}
						menu.Separator()
						if menu.Item(m.SftpRenameEllipsis()).Chosen() {
							a.openRenameDialog(t, remote, entry)
						}
						if menu.Item(m.SftpPermissionsEllipsis()).Chosen() {
							a.openChmodDialog(t, remote, entry)
						}
						if menu.Item(m.SftpCopyPath()).Chosen() {
							copyFullPath(entry)
						}
						menu.Separator()
						if menu.Item(m.CommonDeleteEllipsis()).Chosen() {
							a.openDeleteDialog(t, remote, []fileEntry{entry})
						}
					})

					row.OnClick(func() {
						if p.selecting {
							if p.checked == nil {
								p.checked = map[string]bool{}
							}
							if p.checked[entry.name] {
								delete(p.checked, entry.name)
							} else {
								p.checked[entry.name] = true
							}
							p.selected = entry.name
							return
						}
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

func (a *app) sftpDialogView(c *ui.Context, t *tab) {
	b := t.files
	if b == nil || b.dialog == nil {
		return
	}
	d := b.dialog
	th := c.Theme()
	m := a.msg(c)
	side := m.SftpLocal()
	dir := b.local.dir
	if d.remote {
		side = m.SftpRemote()
		dir = b.remote.dir
	}

	ui.Modal(c, &d.open, func() {
		ui.Column(c.Key(d.kind)).Width(modalWidth(c, 440)).Gap(14).Children(func() {
			switch d.kind {
			case sftpOpNewFolder:
				sheetHeader(c, m.SftpNewFolderTitle(side), m.SftpNewFolderSub(dir))
				insetCard(c, "", func() {
					ui.TextInput(c.Key("sftpName"), &d.name).Label(m.SftpNameLabel()).Placeholder(m.SftpNamePlaceholder()).AutoFocus().OnSubmit(func() {
						a.submitSFTPDialog(t)
					})
				})
				if d.err != "" {
					ui.Text(c, d.err).FontSize(12).TextColor(th.Danger)
				}
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(func() { d.open = false })
					ui.PrimaryButton(c, m.SftpCreateAction()).Disabled(strings.TrimSpace(d.name) == "").OnClick(func() {
						a.submitSFTPDialog(t)
					})
				})

			case sftpOpNewFile:
				sheetHeader(c, m.SftpNewFileTitle(side), m.SftpNewFileSub(dir))
				insetCard(c, "", func() {
					ui.TextInput(c.Key("sftpName"), &d.name).Label(m.SftpNameLabel()).Placeholder(m.SftpNamePlaceholder()).AutoFocus().OnSubmit(func() {
						a.submitSFTPDialog(t)
					})
					if d.remote {
						ui.Checkbox(c.Key("openAfter"), &d.openAfterCreate, m.SftpOpenAfterCreate())
					}
				})
				if d.err != "" {
					ui.Text(c, d.err).FontSize(12).TextColor(th.Danger)
				}
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(func() { d.open = false })
					ui.PrimaryButton(c, m.SftpCreateAction()).Disabled(strings.TrimSpace(d.name) == "").OnClick(func() {
						a.submitSFTPDialog(t)
					})
				})

			case sftpOpRename:
				targetName := ""
				if len(d.targets) > 0 {
					targetName = d.targets[0].name
				}
				sheetHeader(c, m.SftpRenameTitle(targetName), m.SftpRenameSub(dir))
				insetCard(c, "", func() {
					ui.TextInput(c.Key("sftpRename"), &d.name).Label(m.SftpNameLabel()).AutoFocus().OnSubmit(func() {
						a.submitSFTPDialog(t)
					})
				})
				if d.err != "" {
					ui.Text(c, d.err).FontSize(12).TextColor(th.Danger)
				}
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(func() { d.open = false })
					ui.PrimaryButton(c, m.SftpRenameAction()).Disabled(strings.TrimSpace(d.name) == "").OnClick(func() {
						a.submitSFTPDialog(t)
					})
				})

			case sftpOpChmod:
				targetName := ""
				if len(d.targets) > 0 {
					targetName = d.targets[0].name
				}
				sheetHeader(c, m.SftpChmodTitle(targetName), m.SftpChmodSub())
				insetCard(c, "", func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, m.SftpChmodOctal()).FontSize(12.5).FontWeight(500).Width(86)
						ui.TextInput(c.Key("octal"), &d.octal).Label(m.SftpChmodOctal()).Width(96).OnChange(func() {
							d.err = ""
							if parsed, ok := parseOctalMode(d.octal); ok {
								d.mode = parsed
							}
						})
						ui.Spacer(c)
						for _, preset := range []struct {
							label string
							mode  fs.FileMode
						}{
							{"0600", 0o600},
							{"0644", 0o644},
							{"0755", 0o755},
						} {
							ui.Button(c.Key("preset-"+preset.label), preset.label).OnClick(func() {
								d.mode = preset.mode
								d.octal = preset.label
								d.err = ""
							})
						}
					})
					ui.Divider(c)
					permBit := func(key, label string, bit fs.FileMode) {
						on := d.mode&bit != 0
						ui.Checkbox(c.Key(key), &on, label).OnChange(func() {
							if on {
								d.mode |= bit
							} else {
								d.mode &^= bit
							}
							d.octal = formatPerm(d.mode)
							d.err = ""
						})
					}
					permRow := func(prefix, title string, r, w, x fs.FileMode) {
						ui.Row(c.Key(prefix)).Gap(12).AlignItems(ui.Center).Children(func() {
							ui.Text(c, title).FontSize(12.5).FontWeight(500).Width(86)
							permBit(prefix+"r", m.SftpChmodRead(), r)
							permBit(prefix+"w", m.SftpChmodWrite(), w)
							permBit(prefix+"x", m.SftpChmodExec(), x)
						})
					}
					permRow("owner", m.SftpChmodOwner(), 0o400, 0o200, 0o100)
					permRow("group", m.SftpChmodGroup(), 0o040, 0o020, 0o010)
					permRow("other", m.SftpChmodOthers(), 0o004, 0o002, 0o001)
				})
				if d.err != "" {
					ui.Text(c, d.err).FontSize(12).TextColor(th.Danger)
				}
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(func() { d.open = false })
					ui.PrimaryButton(c, m.SftpChmodApply()).OnClick(func() { a.submitSFTPDialog(t) })
				})

			case sftpOpDelete:
				title := m.SftpDeleteMultiTitle(len(d.targets))
				if len(d.targets) == 1 {
					title = m.SftpDeleteTitle(d.targets[0].name)
				}
				hasDir := slices.ContainsFunc(d.targets, func(e fileEntry) bool { return e.dir })
				warn := m.SftpDeleteFileWarn()
				if hasDir {
					warn = m.SftpDeleteDirWarn()
				}
				sheetHeader(c, title, warn)
				if d.err != "" {
					ui.Text(c, d.err).FontSize(12).TextColor(th.Danger)
				}
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(func() { d.open = false })
					ui.Button(c, m.SftpDeleteAction()).OnClick(func() { a.submitSFTPDialog(t) })
				})
			}
		})
	})
	if !d.open && b.dialog == d {
		b.dialog = nil
	}
}
