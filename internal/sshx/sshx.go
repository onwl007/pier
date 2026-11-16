// Package sshx connects to SSH servers and adapts a shell session to the
// terminal plugin's Conn: an io.ReadWriteCloser with Resize.
package sshx

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

// Target is what to connect to and how to authenticate.
type Target struct {
	Address  string
	Port     int
	Username string
	// Password, for password and keyboard-interactive auth.
	Password string
	// KeyPath is a private key file; Passphrase unlocks it when encrypted.
	KeyPath    string
	Passphrase string
	// Jumps are the hosts to go through, as OpenSSH's ProxyJump: the first
	// is dialed directly, each next one through the one before, and the
	// target through the last.
	Jumps []Target
}

// Name is how errors call the target: user@address:port.
func (t Target) Name() string {
	if t.Username != "" {
		return t.Username + "@" + t.addr()
	}
	return t.addr()
}

func (t Target) addr() string {
	port := t.Port
	if port == 0 {
		port = 22
	}
	return net.JoinHostPort(t.Address, strconv.Itoa(port))
}

// Session is a shell on a server, for terminal.Options.Conn.
type Session struct {
	client  *ssh.Client
	jumps   []*ssh.Client // the clients the connection goes through
	session *ssh.Session
	stdin   io.WriteCloser
	out     *io.PipeReader
	once    sync.Once
	done    chan struct{}
}

// Connect dials the target, through its jump hosts if any, authenticates,
// and starts a login shell in a pseudo-terminal of cols×rows.
func Connect(ctx context.Context, t Target, cols, rows int) (*Session, error) {
	var jumps []*ssh.Client
	closeJumps := func() {
		for _, c := range slices.Backward(jumps) {
			c.Close()
		}
	}
	var via *ssh.Client
	for _, j := range t.Jumps {
		c, err := dialClient(ctx, via, j)
		if err != nil {
			closeJumps()
			return nil, fmt.Errorf("jump host %s: %w", j.Name(), err)
		}
		jumps = append(jumps, c)
		via = c
	}
	client, err := dialClient(ctx, via, t)
	if err != nil {
		closeJumps()
		if len(jumps) > 0 {
			return nil, fmt.Errorf("%s (through %d jump hosts): %w", t.Name(), len(jumps), err)
		}
		return nil, err
	}
	s, err := startShell(client, cols, rows)
	if err != nil {
		client.Close()
		closeJumps()
		return nil, err
	}
	s.jumps = jumps
	go s.keepAlive()
	return s, nil
}

// dialClient connects and authenticates to t: directly when via is nil,
// otherwise through via's connection, as a direct-tcpip channel.
func dialClient(ctx context.Context, via *ssh.Client, t Target) (*ssh.Client, error) {
	cfg, err := clientConfig(t)
	if err != nil {
		return nil, err
	}
	var conn net.Conn
	if via == nil {
		d := net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
		conn, err = d.DialContext(ctx, "tcp", t.addr())
	} else {
		conn, err = via.DialContext(ctx, "tcp", t.addr())
	}
	if err != nil {
		return nil, err
	}
	// The handshake honors ctx: closing the connection ends it.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	c, chans, reqs, err := ssh.NewClientConn(conn, t.addr(), cfg)
	stop()
	if err != nil {
		conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	return ssh.NewClient(c, chans, reqs), nil
}

func startShell(client *ssh.Client, cols, rows int) (*Session, error) {
	sess, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	pr, pw := io.Pipe()
	sess.Stdout = pw
	sess.Stderr = pw
	modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 14400, ssh.TTY_OP_OSPEED: 14400}
	if cols <= 0 || rows <= 0 {
		cols, rows = 80, 24
	}
	if err := sess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		sess.Close()
		return nil, err
	}
	// Servers that accept them see the terminal's colors.
	sess.Setenv("COLORTERM", "truecolor")
	if err := sess.Shell(); err != nil {
		sess.Close()
		return nil, err
	}
	s := &Session{client: client, session: sess, stdin: stdin, out: pr, done: make(chan struct{})}
	go func() {
		err := sess.Wait()
		pw.CloseWithError(errOrEOF(err))
		s.Close()
	}()
	return s, nil
}

func errOrEOF(err error) error {
	if err == nil {
		return io.EOF
	}
	if _, ok := errors.AsType[*ssh.ExitError](err); ok {
		return io.EOF
	}
	return err
}

func (s *Session) Read(p []byte) (int, error)  { return s.out.Read(p) }
func (s *Session) Write(p []byte) (int, error) { return s.stdin.Write(p) }

// Resize tells the server the terminal's size; the terminal calls it.
func (s *Session) Resize(cols, rows int) error {
	return s.session.WindowChange(rows, cols)
}

// Close hangs up the session and the connection. It is safe to call more
// than once.
func (s *Session) Close() error {
	s.once.Do(func() {
		close(s.done)
		s.session.Close()
		s.client.Close()
		for _, c := range slices.Backward(s.jumps) {
			c.Close()
		}
		s.out.Close()
	})
	return nil
}

// Done is closed once the session ended.
func (s *Session) Done() <-chan struct{} { return s.done }

func (s *Session) keepAlive() {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-tick.C:
			if _, _, err := s.client.SendRequest("keepalive@openssh.com", true, nil); err != nil {
				s.Close()
				return
			}
		}
	}
}

func clientConfig(t Target) (*ssh.ClientConfig, error) {
	var auths []ssh.AuthMethod
	if t.KeyPath != "" {
		signer, err := loadKey(t.KeyPath, t.Passphrase)
		if err != nil {
			return nil, err
		}
		auths = append(auths, ssh.PublicKeys(signer))
	}
	if t.Password != "" {
		pw := t.Password
		auths = append(auths, ssh.Password(pw),
			ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range answers {
					answers[i] = pw
				}
				return answers, nil
			}))
	}
	if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
		if conn, err := net.Dial("unix", sock); err == nil {
			auths = append(auths, ssh.PublicKeysCallback(agent.NewClient(conn).Signers))
		}
	}
	user := t.Username
	if user == "" {
		user = os.Getenv("USER")
	}
	return &ssh.ClientConfig{
		User:            user,
		Auth:            auths,
		HostKeyCallback: trustOnFirstUse(),
		Timeout:         15 * time.Second,
	}, nil
}

func loadKey(path, passphrase string) (ssh.Signer, error) {
	data, err := os.ReadFile(expandHome(path))
	if err != nil {
		return nil, fmt.Errorf("read key: %w", err)
	}
	signer, err := ssh.ParsePrivateKey(data)
	if _, ok := errors.AsType[*ssh.PassphraseMissingError](err); ok {
		if passphrase == "" {
			return nil, errors.New("the private key is encrypted: enter its passphrase")
		}
		return ssh.ParsePrivateKeyWithPassphrase(data, []byte(passphrase))
	}
	return signer, err
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

var knownHostsMu sync.Mutex

// KnownHostsPath returns the known_hosts file, ~/.ssh/known_hosts, shared
// with OpenSSH; a variable for tests.
// $MYGOTERM_KNOWN_HOSTS names another file, for end-to-end tests.
var KnownHostsPath = func() string {
	if p := os.Getenv("MYGOTERM_KNOWN_HOSTS"); p != "" {
		return p
	}
	return expandHome("~/.ssh/known_hosts")
}

// trustOnFirstUse checks host keys against known_hosts, records keys of
// hosts it has never seen, and refuses keys that changed.
func trustOnFirstUse() ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		knownHostsMu.Lock()
		defer knownHostsMu.Unlock()
		path := KnownHostsPath()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if f, err := os.OpenFile(path, os.O_CREATE|os.O_RDONLY, 0o600); err == nil {
			f.Close()
		}
		check, err := knownhosts.New(path)
		if err != nil {
			return err
		}
		err = check(hostname, remote, key)
		if keyErr, ok := errors.AsType[*knownhosts.KeyError](err); ok {
			if len(keyErr.Want) > 0 {
				return fmt.Errorf("HOST KEY CHANGED for %s (now %s): possible man-in-the-middle; fix %s if expected",
					hostname, ssh.FingerprintSHA256(key), path)
			}
			return appendKnownHost(path, hostname, key)
		}
		return err
	}
}

func appendKnownHost(path, hostname string, key ssh.PublicKey) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	if st, err := f.Stat(); err == nil && st.Size() > 0 && !endsWithNewline(path) {
		w.WriteString("\n")
	}
	fmt.Fprintln(w, knownhosts.Line([]string{knownhosts.Normalize(hostname)}, key))
	return w.Flush()
}

func endsWithNewline(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer f.Close()
	var b [1]byte
	if st, err := f.Stat(); err != nil || st.Size() == 0 {
		return true
	} else if _, err := f.ReadAt(b[:], st.Size()-1); err != nil {
		return true
	}
	return b[0] == '\n'
}
