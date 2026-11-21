package sshx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"time"
	"uuid"

	"github.com/pkg/sftp"
)

// WithSFTP gives each job its own subsystem channel. Canceling blocked file
// I/O closes only that channel, leaving the interactive shell connected.
func (s *Session) WithSFTP(ctx context.Context, work func(*sftp.Client) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ch, err := s.client.NewSession()
	if err != nil {
		return err
	}
	defer ch.Close()
	// Let the copy loop notice cancellation and unlink its staging file.
	// Still interrupt the subsystem if the peer stops answering requests.
	finished := make(chan struct{})
	defer close(finished)
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-finished:
		case <-time.After(250 * time.Millisecond):
			ch.Close()
		}
	})
	defer stop()
	input, err := ch.StdinPipe()
	if err != nil {
		return err
	}
	output, err := ch.StdoutPipe()
	if err != nil {
		return err
	}
	if err := ch.RequestSubsystem("sftp"); err != nil {
		return fmt.Errorf("start SFTP: %w", err)
	}
	c, err := sftp.NewClientPipe(output, input)
	if err != nil {
		return err
	}
	defer c.Close()
	err = work(c)
	if ctx.Err() != nil && !errors.Is(err, ctx.Err()) {
		return errors.Join(ctx.Err(), err)
	}
	return err
}

type FileProgress func(done, total int64)

func copyFile(ctx context.Context, dst io.Writer, src io.Reader, total int64, progress FileProgress) error {
	var done int64
	buf := make([]byte, 64<<10)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := src.Read(buf)
		if n > 0 {
			written, e := dst.Write(buf[:n])
			if e != nil {
				return e
			}
			if written != n {
				return io.ErrShortWrite
			}
			done += int64(n)
			if progress != nil {
				progress(done, total)
			}
		}
		if errors.Is(err, io.EOF) {
			if done != total {
				return errors.New("source size changed during transfer")
			}
			return ctx.Err()
		}
		if err != nil {
			return err
		}
	}
}

// WriteRemote stages bytes next to the destination before publishing them.
// Standard SFTP rename requires the destination to be absent. Replacing an
// existing file uses the server's atomic POSIX rename extension.
func WriteRemote(ctx context.Context, c *sftp.Client, destination string, src io.Reader, size int64, mode fs.FileMode, replace bool, progress FileProgress) (result error) {
	if replace {
		if _, ok := c.HasExtension("posix-rename@openssh.com"); !ok {
			return errors.New("this server cannot atomically replace an existing file (POSIX rename unavailable)")
		}
	}
	info, err := c.Lstat(destination)
	if err == nil {
		if !replace {
			return fs.ErrExist
		}
		if !info.Mode().IsRegular() {
			return errors.New("destination is not a regular file")
		}
		mode = info.Mode()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tmp := path.Join(path.Dir(destination), ".mygoterm-"+uuid.New().String()+".part")
	f, err := c.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return err
	}
	defer func() {
		if cleanup := c.Remove(tmp); cleanup != nil && !errors.Is(cleanup, fs.ErrNotExist) {
			result = errors.Join(result, fmt.Errorf("could not clean up remote staging file %s: %w", tmp, cleanup))
		}
	}()
	if err = f.Chmod(0600); err == nil {
		err = copyFile(ctx, f, src, size, progress)
	}
	if err == nil {
		err = f.Chmod(mode.Perm())
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if replace {
		return c.PosixRename(tmp, destination)
	}
	// Prefer hard-link publication where available: no concurrent writer can
	// be overwritten even on servers with nonstandard rename behavior.
	if _, ok := c.HasExtension("hardlink@openssh.com"); ok {
		return c.Link(tmp, destination)
	}
	return c.Rename(tmp, destination)
}

func UploadFile(ctx context.Context, c *sftp.Client, source, destination string, replace bool, progress FileProgress) error {
	info, err := os.Stat(source)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("select a regular file")
	}
	f, err := os.Open(source)
	if err != nil {
		return err
	}
	defer f.Close()
	return WriteRemote(ctx, c, destination, f, info.Size(), info.Mode(), replace, progress)
}

func DownloadFile(ctx context.Context, c *sftp.Client, source, destination string, replace bool, progress FileProgress) error {
	mode := fs.FileMode(0600)
	if info, err := os.Lstat(destination); err == nil {
		mode = info.Mode().Perm()
		if !replace {
			return fs.ErrExist
		}
		if !info.Mode().IsRegular() {
			return errors.New("destination is not a regular file")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := c.Open(source)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("select a regular file")
	}
	tmp, err := os.CreateTemp(filepath.Dir(destination), ".mygoterm-*.part")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = copyFile(ctx, tmp, f, info.Size(), progress)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if replace {
		return os.Rename(tmp.Name(), destination)
	}
	return os.Link(tmp.Name(), destination)
}
