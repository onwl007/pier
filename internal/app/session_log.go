package app

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"mygoterm/internal/sshx"
)

// sessionLog captures the output stream before Ghostty interprets it.
// The terminal reader and the window can write and stop concurrently.
type sessionLog struct {
	mu         sync.Mutex
	file       *os.File
	started    time.Time // nonzero for asciicast recordings
	partial    []byte    // trailing bytes of an incomplete UTF-8 character
	cols, rows int
	onError    func(error)
}

func castPath(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".cast")
}

func openLog(path string) (*os.File, error) {
	if castPath(path) {
		return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	}
	if info, err := os.Stat(path); err == nil && !info.Mode().IsRegular() {
		return nil, errors.New("select a regular file")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
}

func (l *sessionLog) start(file *os.File, cols, rows int) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if castPath(file.Name()) {
		if _, err := fmt.Fprintf(file, "{\"version\":2,\"width\":%d,\"height\":%d}\n", cols, rows); err != nil {
			return errors.Join(err, file.Close())
		}
		l.started = time.Now()
	}
	l.file, l.cols, l.rows = file, cols, rows
	return nil
}

func (l *sessionLog) path() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		return l.file.Name()
	}
	return ""
}

func (l *sessionLog) stop() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	var err error
	if len(l.partial) > 0 {
		err = l.event("o", string(utf8.RuneError))
	}
	return errors.Join(err, l.close())
}

// Caller holds mu.
func (l *sessionLog) close() error {
	err := l.file.Close()
	l.file = nil
	l.partial = nil
	l.started = time.Time{}
	return err
}

func (l *sessionLog) event(kind, value string) error {
	line, err := json.Marshal([3]any{time.Since(l.started).Seconds(), kind, value})
	if err != nil {
		return err
	}
	_, err = l.file.Write(append(line, '\n'))
	return err
}

func (l *sessionLog) resize(cols, rows int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.started.IsZero() || (cols == l.cols && rows == l.rows) {
		return
	}
	l.cols, l.rows = cols, rows
	l.check(l.event("r", fmt.Sprintf("%dx%d", cols, rows)))
}

func (l *sessionLog) check(err error) {
	if err != nil {
		l.onError(errors.Join(err, l.close()))
	}
}

func (l *sessionLog) output(p []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return
	}
	if l.started.IsZero() {
		_, err := l.file.Write(p)
		l.check(err)
		return
	}
	if len(l.partial) > 0 {
		p = append(l.partial, p...)
	}
	// A PTY read may end mid-character. Preserve that suffix for the next read.
	end := len(p)
	if end > 0 {
		start := end - 1
		for start > 0 && end-start < utf8.UTFMax && !utf8.RuneStart(p[start]) {
			start--
		}
		if !utf8.FullRune(p[start:]) {
			end = start
		}
	}
	l.partial = bytes.Clone(p[end:])
	if end > 0 {
		l.check(l.event("o", strings.ToValidUTF8(string(p[:end]), string(utf8.RuneError))))
	}
}

type loggedSession struct {
	*sshx.Session
	log *sessionLog
}

func (s loggedSession) Read(p []byte) (int, error) {
	n, err := s.Session.Read(p)
	if n > 0 {
		s.log.output(p[:n])
	}
	return n, err
}

func (s loggedSession) Resize(cols, rows int) error {
	if err := s.Session.Resize(cols, rows); err != nil {
		return err
	}
	s.log.resize(cols, rows)
	return nil
}

type logDialog struct {
	open, busy bool
	log        *sessionLog
	tab        *tab
	path, err  string
}

func (a *app) logControls(c *ui.Context, t *tab) {
	th := c.Theme()
	if path := t.log.path(); path != "" {
		toolbarChip(c, "stopLog", "Stop log", "Stop log", "Recording to "+path,
			"record.circle", iconRecord, true, th.Danger, func() {
				if err := t.log.stop(); err != nil {
					a.toast = err.Error()
				} else {
					a.toast = "Session log saved to " + path
				}
			})
		return
	}
	toolbarChip(c, "startLog", "Log…", "Log…", "Record terminal output",
		"record.circle", iconRecord, false, th.TextMuted, func() {
			dir, _ := os.UserHomeDir()
			a.logging = &logDialog{open: true, tab: t, log: t.log, path: filepath.Join(dir, time.Now().Format("MyGoTerm-20060102-150405.log"))}
		})
}

func (a *app) logDialogView(c *ui.Context) {
	d := a.logging
	if d == nil || !d.open {
		return
	}
	if d.tab.log != d.log || d.tab.state != tabConnected {
		d.open = false
		return
	}
	ui.Modal(c, &d.open, func() {
		ui.Column(c).Width(440).Gap(14).Children(func() {
			sheetHeader(c, "Record terminal output", "Use a new .cast file for timed playback. Other files append raw terminal output.")
			insetCard(c, "OUTPUT FILE", func() {
				ui.TextInput(c, &d.path).Label("Log file").AutoFocus()
			})
			if d.err != "" {
				ui.Text(c, d.err).FontSize(12).TextColor(c.Theme().Danger)
			}
			ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
				ui.Button(c, "Cancel").OnClick(func() { d.open = false })
				ui.PrimaryButton(c, "Start logging").Disabled(d.busy || d.path == "").OnClick(func() {
					if !filepath.IsAbs(d.path) {
						d.err = "Enter an absolute file path."
						return
					}
					d.busy = true
					path := d.path
					go func() {
						file, err := openLog(path)
						a.post(func() {
							d.busy = false
							if a.logging != d || !d.open || d.tab.log != d.log || d.tab.state != tabConnected {
								if file != nil {
									file.Close()
								}
								return
							}
							if err != nil {
								d.err = err.Error()
								return
							}
							cols, rows := d.tab.term.Size()
							if err := d.log.start(file, cols, rows); err != nil {
								d.err = err.Error()
								return
							}
							d.open = false
						})
					}()
				})
			})
		})
	})
}
