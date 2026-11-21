//go:build (darwin && !ios) || (linux && !android)

package platform

import (
	"cmp"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/egoist/mygo/plugins/terminal"
	"golang.org/x/sys/unix"
)

type unixLocalShell struct{}

func currentLocalShell() LocalShellProvider { return unixLocalShell{} }

// localPTY exposes the shell's output to the same recorder used by SSH.
// Input always goes directly to the PTY, including when echo is disabled.
type localPTY struct {
	*os.File
	process  *os.Process
	done     chan struct{}
	recorder ShellRecorder
}

func (unixLocalShell) Configure(opts *terminal.Options, shell string, rec ShellRecorder) error {
	defaultShell := "/bin/sh"
	if runtime.GOOS == "darwin" {
		defaultShell = "/bin/zsh"
	}
	program := cmp.Or(shell, os.Getenv("SHELL"), defaultShell)
	cmd := exec.Command(program)
	if shell == "" {
		cmd.Args[0] = "-" + filepath.Base(program)
	}
	dir, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	if os.Getenv("LANG") == "" && os.Getenv("LC_ALL") == "" && os.Getenv("LC_CTYPE") == "" {
		cmd.Env = append(cmd.Env, "LANG=en_US.UTF-8")
	}
	opts.ShellIntegration = filepath.Base(program) == "zsh"
	var integrationDir string
	if opts.ShellIntegration {
		cmd.Env, integrationDir, err = zshEnvironment(cmd.Env)
		if err != nil {
			return err
		}
	}
	master, err := startPTY(cmd)
	if err != nil {
		if integrationDir != "" {
			os.RemoveAll(integrationDir)
		}
		return err
	}
	conn := &localPTY{File: master, process: cmd.Process, done: make(chan struct{}), recorder: rec}
	go func() {
		cmd.Wait()
		if integrationDir != "" {
			os.RemoveAll(integrationDir)
		}
		close(conn.done)
	}()
	opts.Conn = conn
	opts.NoExitMessage = true
	return nil
}

// Use a nonblocking master registered with Go's poller so Close wakes
// a pending Read or Write even if another process keeps the slave open.
func startPTY(cmd *exec.Cmd) (*os.File, error) {
	master, slave, err := pty.Open()
	if err != nil {
		return nil, err
	}
	defer master.Close()
	defer slave.Close()
	if err := pty.Setsize(master, &pty.Winsize{Rows: 24, Cols: 80}); err != nil {
		return nil, err
	}
	fd, err := unix.FcntlInt(master.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return nil, err
	}
	pollable := os.NewFile(uintptr(fd), "local shell PTY")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		pollable.Close()
		return nil, err
	}
	return pollable, nil
}

func (p *localPTY) Read(buf []byte) (int, error) {
	n, err := p.File.Read(buf)
	if n > 0 && p.recorder != nil {
		p.recorder.Output(buf[:n])
	}
	if errors.Is(err, syscall.EIO) {
		err = io.EOF
	}
	return n, err
}

func (p *localPTY) ResizePixels(cols, rows, cellWidth, cellHeight int) error {
	clamp := func(n int) uint16 { return uint16(max(0, min(n, 65535))) }
	raw, err := p.SyscallConn()
	if err != nil {
		return err
	}
	var ioctlErr error
	err = raw.Control(func(fd uintptr) {
		ioctlErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Col: clamp(cols), Row: clamp(rows), Xpixel: clamp(cols * cellWidth), Ypixel: clamp(rows * cellHeight)})
	})
	if err := errors.Join(err, ioctlErr); err != nil {
		return err
	}
	if p.recorder != nil {
		p.recorder.Resize(cols, rows)
	}
	return nil
}

func (p *localPTY) Close() error {
	// A blocked read can retain the master until the foreground exits.
	// Signal the shell before closing, and reap shells that ignore hangup.
	_ = p.process.Signal(syscall.SIGHUP)
	go func() {
		select {
		case <-p.done:
		case <-time.After(2 * time.Second):
			p.process.Kill()
		}
	}()
	return p.File.Close()
}
