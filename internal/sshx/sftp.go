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
	"strings"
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

// TransferItem describes one regular file transfer planned from a file or directory tree.
type TransferItem struct {
	Source      string
	Destination string
	Download    bool
	Size        int64
}

// PlanUpload expands a local file or directory tree into remote directories to
// create and regular files to upload. Symlinks inside walked directories are skipped.
func PlanUpload(source, remoteDest string) (dirs []string, files []TransferItem, err error) {
	info, err := os.Stat(source)
	if err != nil {
		return nil, nil, err
	}
	if info.Mode().IsRegular() {
		return nil, []TransferItem{{Source: source, Destination: remoteDest, Size: info.Size()}}, nil
	}
	if !info.IsDir() {
		return nil, nil, errors.New("select a regular file or folder")
	}
	err = filepath.WalkDir(source, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(source, p)
		if err != nil {
			return err
		}
		target := remoteDest
		if rel != "." {
			target = path.Join(remoteDest, filepath.ToSlash(rel))
		}
		if d.IsDir() {
			dirs = append(dirs, target)
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		files = append(files, TransferItem{Source: p, Destination: target, Size: fi.Size()})
		return nil
	})
	return dirs, files, err
}

// PlanDownload expands a remote file or directory tree into local directories to
// create and regular files to download. Entry names are validated against path
// traversal and symlinks inside walked directories are skipped.
func PlanDownload(ctx context.Context, c *sftp.Client, remoteSrc, localDest string) (dirs []string, files []TransferItem, err error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	info, err := c.Stat(remoteSrc)
	if err != nil {
		return nil, nil, err
	}
	if info.Mode().IsRegular() {
		return nil, []TransferItem{{Source: remoteSrc, Destination: localDest, Download: true, Size: info.Size()}}, nil
	}
	if !info.IsDir() {
		return nil, nil, errors.New("select a regular file or folder")
	}
	var walk func(rdir, ldir string) error
	walk = func(rdir, ldir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		dirs = append(dirs, ldir)
		entries, err := c.ReadDirContext(ctx, rdir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := entry.Name()
			if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
				continue
			}
			if entry.Mode()&fs.ModeSymlink != 0 {
				continue
			}
			rchild := path.Join(rdir, name)
			lchild := filepath.Join(ldir, name)
			if entry.IsDir() {
				if err := walk(rchild, lchild); err != nil {
					return err
				}
				continue
			}
			if !entry.Mode().IsRegular() {
				continue
			}
			files = append(files, TransferItem{Source: rchild, Destination: lchild, Download: true, Size: entry.Size()})
		}
		return nil
	}
	if err := walk(remoteSrc, localDest); err != nil {
		return nil, nil, err
	}
	return dirs, files, nil
}

// CreateEmptyRemote creates an empty regular file on the remote host, failing
// with fs.ErrExist if a file or directory already exists at destination.
func CreateEmptyRemote(ctx context.Context, c *sftp.Client, destination string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := c.Lstat(destination); err == nil {
		return fs.ErrExist
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := c.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
	if err != nil {
		return err
	}
	err = f.Chmod(0644)
	return errors.Join(err, f.Close())
}

// RenameRemote renames a remote file or directory without overwriting an existing target.
func RenameRemote(c *sftp.Client, oldPath, newPath string) error {
	if oldPath == "" || newPath == "" {
		return errors.New("path cannot be empty")
	}
	if oldPath == newPath {
		return nil
	}
	if _, err := c.Lstat(newPath); err == nil {
		return fs.ErrExist
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return c.Rename(oldPath, newPath)
}

// ChmodRemote updates the permission bits of a remote file or directory.
func ChmodRemote(c *sftp.Client, target string, perm fs.FileMode) error {
	return c.Chmod(target, perm.Perm())
}

// RemoveAllRemote removes a remote file, symlink, or recursively deletes a directory
// without following symlinks.
func RemoveAllRemote(ctx context.Context, c *sftp.Client, target string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	clean := path.Clean(target)
	if clean == "" || clean == "." || clean == "/" {
		return errors.New("refusing to remove root directory")
	}
	info, err := c.Lstat(clean)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
		return c.Remove(clean)
	}
	entries, err := c.ReadDirContext(ctx, clean)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == "." || name == ".." || strings.Contains(name, "/") {
			continue
		}
		if err := RemoveAllRemote(ctx, c, path.Join(clean, name)); err != nil {
			return err
		}
	}
	return c.RemoveDirectory(clean)
}
