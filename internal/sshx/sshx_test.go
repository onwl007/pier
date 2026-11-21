package sshx

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// server is an SSH server that echoes what the shell is sent, and reports
// window changes as "size COLSxROWS" lines.
type server struct {
	addr     string
	port     int
	testHome string
	password string
	key      ssh.PublicKey // the client key it accepts
	hostKey  ssh.Signer
	// forwards counts the direct-tcpip channels it opened, as a jump host.
	forwards          atomic.Int32
	ignoreKeepAlive   atomic.Bool
	keepAliveRequests atomic.Int32
}

func newServer(t *testing.T, password string, clientKey ssh.PublicKey, configure ...func(*ssh.ServerConfig)) *server {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	hostKey, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	s := &server{testHome: t.TempDir(), password: password, key: clientKey, hostKey: hostKey}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if s.password != "" && string(pw) == s.password {
				return nil, nil
			}
			return nil, fmt.Errorf("denied")
		},
		PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			if s.key != nil && string(k.Marshal()) == string(s.key.Marshal()) {
				return nil, nil
			}
			return nil, fmt.Errorf("denied")
		},
	}
	for _, apply := range configure {
		apply(cfg)
	}
	cfg.AddHostKey(hostKey)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	s.addr = "127.0.0.1"
	s.port = ln.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c, cfg)
		}
	}()
	return s
}

func (s *server) serve(c net.Conn, cfg *ssh.ServerConfig) {
	serverConn, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	go func() {
		listeners := map[string]net.Listener{}
		defer func() {
			for _, ln := range listeners {
				ln.Close()
			}
		}()
		for req := range reqs {
			if req.Type == "tcpip-forward" || req.Type == "cancel-tcpip-forward" {
				testRemoteRequest(serverConn, req, listeners)
				continue
			}
			if req.Type == "keepalive@openssh.com" {
				s.keepAliveRequests.Add(1)
				if s.ignoreKeepAlive.Load() {
					continue
				}
			}
			if req.WantReply {
				req.Reply(false, nil)
			}
		}
	}()
	for nc := range chans {
		if nc.ChannelType() == "direct-tcpip" {
			go s.forward(nc)
			continue
		}
		ch, reqs, err := nc.Accept()
		if err != nil {
			continue
		}
		go func() {
			for req := range reqs {
				switch req.Type {
				case "subsystem":
					var args struct{ Name string }
					if ssh.Unmarshal(req.Payload, &args) != nil || args.Name != "sftp" {
						req.Reply(false, nil)
						continue
					}
					files, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(s.testHome))
					req.Reply(err == nil, nil)
					if err == nil {
						files.Serve()
						files.Close()
					}
					return
				case "pty-req":
					// string term, uint32 cols, uint32 rows, …
					n := binary.BigEndian.Uint32(req.Payload)
					p := req.Payload[4+n:]
					fmt.Fprintf(ch, "pty %dx%d\r\n", binary.BigEndian.Uint32(p), binary.BigEndian.Uint32(p[4:]))
					req.Reply(true, nil)
				case "window-change":
					fmt.Fprintf(ch, "size %dx%d\r\n", binary.BigEndian.Uint32(req.Payload), binary.BigEndian.Uint32(req.Payload[4:]))
				case "exec":
					var args struct{ Command string }
					if ssh.Unmarshal(req.Payload, &args) != nil || args.Command != installPublicKey {
						req.Reply(false, nil)
						continue
					}
					req.Reply(true, nil)
					cmd := exec.Command("/bin/sh", "-c", installPublicKey)
					cmd.Env = []string{"HOME=" + s.testHome, "PATH=/usr/bin:/bin"}
					cmd.Stdin = ch
					status := uint32(0)
					if err := cmd.Run(); err != nil {
						status = 1
					}
					ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
					ch.Close()
				case "shell":
					req.Reply(true, nil)
					go func() {
						io.Copy(ch, ch) // echo
					}()
				default:
					req.Reply(false, nil)
				}
			}
		}()
	}
}

// forward serves a direct-tcpip channel: a jump host's connection on to
// the next host.
func (s *server) forward(nc ssh.NewChannel) {
	var req struct {
		Host       string
		Port       uint32
		OriginHost string
		OriginPort uint32
	}
	if err := ssh.Unmarshal(nc.ExtraData(), &req); err != nil {
		nc.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	conn, err := net.Dial("tcp", net.JoinHostPort(req.Host, strconv.Itoa(int(req.Port))))
	if err != nil {
		nc.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		conn.Close()
		return
	}
	s.forwards.Add(1)
	go ssh.DiscardRequests(reqs)
	testRelay(conn, ch)
}

func useTempKnownHosts(t *testing.T) string {
	path := filepath.Join(t.TempDir(), "known_hosts")
	old := KnownHostsPath
	KnownHostsPath = func() string { return path }
	t.Cleanup(func() { KnownHostsPath = old })
	t.Setenv("SSH_AUTH_SOCK", "")
	return path
}

// readUntil reads from r until it has read want, or fails.
func readUntil(t *testing.T, r io.Reader, want string) {
	t.Helper()
	done := make(chan string, 1)
	go func() {
		var got []byte
		buf := make([]byte, 256)
		for !strings.Contains(string(got), want) {
			n, err := r.Read(buf)
			got = append(got, buf[:n]...)
			if err != nil {
				break
			}
		}
		done <- string(got)
	}()
	select {
	case got := <-done:
		if !strings.Contains(got, want) {
			t.Fatalf("read %q, want %q", got, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("no %q", want)
	}
}

// A password logs in, the shell gets a PTY of the size asked for, typing
// echoes, and Resize reaches the server as a window change.
func TestPasswordShellAndResize(t *testing.T) {
	useTempKnownHosts(t)
	srv := newServer(t, "secret", nil)
	s, err := Connect(context.Background(), Target{Address: srv.addr, Port: srv.port, Username: "me", Password: "secret"}, 100, 30)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	readUntil(t, s, "pty 100x30")
	if _, err := s.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	readUntil(t, s, "hello")
	if err := s.Resize(132, 43); err != nil {
		t.Fatal(err)
	}
	readUntil(t, s, "size 132x43")
}

// A wrong password fails to connect.
func TestWrongPassword(t *testing.T) {
	useTempKnownHosts(t)
	srv := newServer(t, "secret", nil)
	_, err := Connect(context.Background(), Target{Address: srv.addr, Port: srv.port, Username: "me", Password: "nope"}, 80, 24)
	if err == nil {
		t.Fatal("connected with a wrong password")
	}
}

// An encrypted private key file logs in with its passphrase, and asks for
// one without it.
func TestEncryptedKey(t *testing.T) {
	useTempKnownHosts(t)
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	block, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte("pass"))
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600)
	sshPub, _ := ssh.NewPublicKey(pub)
	srv := newServer(t, "", sshPub)

	target := Target{Address: srv.addr, Port: srv.port, Username: "me", KeyPath: keyPath}
	if _, err := Connect(context.Background(), target, 80, 24); err == nil || !strings.Contains(err.Error(), "passphrase") {
		t.Fatalf("without a passphrase: %v", err)
	}
	target.Passphrase = "pass"
	s, err := Connect(context.Background(), target, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
}

// A host's key is recorded the first time, accepted after, and refused
// once it changed.
func TestTrustOnFirstUse(t *testing.T) {
	path := useTempKnownHosts(t)
	srv := newServer(t, "pw", nil)
	target := Target{Address: srv.addr, Port: srv.port, Username: "me", Password: "pw"}
	for range 2 {
		s, err := Connect(context.Background(), target, 80, 24)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
	}
	data, _ := os.ReadFile(path)
	if n := strings.Count(string(data), "\n"); n != 1 {
		t.Fatalf("known_hosts has %d lines:\n%s", n, data)
	}
	if !strings.Contains(string(data), "[127.0.0.1]:"+strconv.Itoa(srv.port)) {
		t.Fatalf("known_hosts: %s", data)
	}
	// Another server on the same address and port, as a new host key.
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	srv.hostKey, _ = ssh.NewSignerFromKey(priv)
	other := newServer(t, "pw", nil)
	os.WriteFile(path, []byte(strings.ReplaceAll(string(data), strconv.Itoa(srv.port), strconv.Itoa(other.port))), 0o600)
	_, err := Connect(context.Background(), Target{Address: other.addr, Port: other.port, Username: "me", Password: "pw"}, 80, 24)
	changed, ok := errors.AsType[*HostKeyChangedError](err)
	if !ok || !strings.Contains(err.Error(), "HOST KEY CHANGED") || changed.Line != 1 || changed.KnownHosts != path {
		t.Fatalf("changed key: %v", err)
	}
}

// ConfirmHostKey is asked about a new host only: refusing records
// nothing and fails, trusting records the key, and a host known already
// is not asked about again.
func TestConfirmHostKey(t *testing.T) {
	path := useTempKnownHosts(t)
	srv := newServer(t, "pw", nil)
	var asked []HostKey
	answer := false
	target := Target{Address: srv.addr, Port: srv.port, Password: "pw",
		ConfirmHostKey: func(_ context.Context, k HostKey) bool {
			asked = append(asked, k)
			return answer
		}}
	if _, err := Connect(t.Context(), target, 80, 24); !errors.Is(err, ErrHostKeyRejected) {
		t.Fatalf("refused: %v", err)
	}
	if data, _ := os.ReadFile(path); len(data) != 0 {
		t.Fatalf("refused key recorded: %s", data)
	}
	answer = true
	for range 2 {
		s, err := Connect(t.Context(), target, 80, 24)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
	}
	want := HostKey{Host: "[127.0.0.1]:" + strconv.Itoa(srv.port), Type: "ssh-ed25519", Fingerprint: ssh.FingerprintSHA256(srv.hostKey.PublicKey())}
	if len(asked) != 2 || asked[0] != want || asked[1] != want {
		t.Fatalf("asked %+v, want twice %+v", asked, want)
	}
}

// Canceling while the user is asked ends the connection with ctx's error.
func TestConfirmHostKeyCanceled(t *testing.T) {
	useTempKnownHosts(t)
	srv := newServer(t, "pw", nil)
	ctx, cancel := context.WithCancel(t.Context())
	_, err := Connect(ctx, Target{Address: srv.addr, Port: srv.port, Password: "pw",
		ConfirmHostKey: func(ctx context.Context, _ HostKey) bool {
			cancel()
			<-ctx.Done()
			return false
		}}, 80, 24)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
}

// The session ends reading with EOF once closed.
func TestCloseEndsRead(t *testing.T) {
	useTempKnownHosts(t)
	srv := newServer(t, "pw", nil)
	s, err := Connect(context.Background(), Target{Address: srv.addr, Port: srv.port, Username: "me", Password: "pw"}, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	readUntil(t, s, "pty")
	s.Close()
	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done not closed")
	}
	if _, err := s.Read(make([]byte, 10)); err == nil {
		t.Fatal("read after close")
	}
}

// A target reached through two jump hosts: each hop authenticates on its
// own, the first dials the second, the second the target, and closing the
// session hangs up every hop.
func TestJumpChain(t *testing.T) {
	useTempKnownHosts(t)
	j1 := newServer(t, "one", nil)
	j2 := newServer(t, "two", nil)
	dst := newServer(t, "three", nil)
	target := Target{
		Address: dst.addr, Port: dst.port, Username: "me", Password: "three",
		Jumps: []Target{
			{Address: j1.addr, Port: j1.port, Username: "a", Password: "one"},
			{Address: j2.addr, Port: j2.port, Username: "b", Password: "two"},
		},
	}
	var hops []string
	target.OnHop = func(i int, endpoint string) {
		if i != len(hops) {
			t.Fatalf("hop index %d after %v", i, hops)
		}
		hops = append(hops, endpoint)
	}
	s, err := Connect(t.Context(), target, 80, 24)
	if !slices.Equal(hops, []string{target.Jumps[0].Name(), target.Jumps[1].Name(), target.Name()}) {
		t.Fatalf("reported hops %v", hops)
	}
	if err != nil {
		t.Fatal(err)
	}
	readUntil(t, s, "pty 80x24")
	if j1.forwards.Load() != 1 || j2.forwards.Load() != 1 || dst.forwards.Load() != 0 {
		t.Fatalf("forwards %d %d %d", j1.forwards.Load(), j2.forwards.Load(), dst.forwards.Load())
	}
	s.Write([]byte("hi\n"))
	readUntil(t, s, "hi")
	s.Close()
	for _, c := range s.jumps {
		if _, _, err := c.SendRequest("ping", true, nil); err == nil {
			t.Fatal("a jump connection outlived the session")
		}
	}
}

// A jump host refusing its login is named in the error.
func TestJumpChainBadHop(t *testing.T) {
	useTempKnownHosts(t)
	j := newServer(t, "one", nil)
	dst := newServer(t, "two", nil)
	var hops []int
	_, err := Connect(t.Context(), Target{
		Address: dst.addr, Port: dst.port, Password: "two",
		OnHop: func(index int, _ string) { hops = append(hops, index) },
		Jumps: []Target{{Address: j.addr, Port: j.port, Username: "a", Password: "wrong"}},
	}, 80, 24)
	if !slices.Equal(hops, []int{0}) {
		t.Fatalf("failed route reported hops %v", hops)
	}
	if err == nil || !strings.Contains(err.Error(), "jump host a@") || !strings.Contains(err.Error(), "unable to authenticate") {
		t.Fatalf("err %v", err)
	}
}

func TestKeyboardInteractive(t *testing.T) {
	useTempKnownHosts(t)
	questions := []string{"Account", "One-time code"}
	echo := []bool{true, false}
	srv := newServer(t, "", nil, func(cfg *ssh.ServerConfig) {
		cfg.KeyboardInteractiveCallback = func(meta ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			answers, err := challenge(meta.User(), "Verify your login", questions, echo)
			if err != nil {
				return nil, err
			}
			if !slices.Equal(answers, []string{"alice", "123456"}) {
				return nil, errors.New("incorrect challenge answers")
			}
			return nil, nil
		}
	})
	target := Target{Address: srv.addr, Port: srv.port, Username: "alice", Challenge: func(user, instruction string, prompts []string, visible []bool) ([]string, error) {
		if user != "alice" || instruction != "Verify your login" || !slices.Equal(prompts, questions) || !slices.Equal(visible, echo) {
			return nil, errors.New("unexpected challenge")
		}
		return []string{"alice", "123456"}, nil
	}}
	session, err := Connect(t.Context(), target, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	readUntil(t, session, "pty 80x24")
}

func TestPromptForSessionPassword(t *testing.T) {
	useTempKnownHosts(t)
	srv := newServer(t, "temporary", nil)
	prompted := false
	session, err := Connect(t.Context(), Target{Address: srv.addr, Port: srv.port, Username: "dev", AskPassword: func() (string, error) { prompted = true; return "temporary", nil }}, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if !prompted {
		t.Fatal("password prompt was skipped")
	}
	readUntil(t, session, "pty 80x24")
}

func TestKeepAliveSilentPeer(t *testing.T) {
	useTempKnownHosts(t)
	srv := newServer(t, "pw", nil)
	srv.ignoreKeepAlive.Store(true)
	target := Target{Address: srv.addr, Port: srv.port, Password: "pw", KeepAliveInterval: new(15 * time.Millisecond)}
	session, err := Connect(t.Context(), target, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	readUntil(t, session, "pty")
	select {
	case <-session.Done():
	case <-time.After(4 * time.Second):
		t.Fatal("unanswered probe did not end session")
	}
	if !session.Interrupted() || srv.keepAliveRequests.Load() == 0 {
		t.Fatal("silent peer was not classified as interrupted")
	}
	target.KeepAliveInterval = new(time.Duration(0))
	disabled, err := Connect(t.Context(), target, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer disabled.Close()
	before := srv.keepAliveRequests.Load()
	select {
	case <-disabled.Done():
		t.Fatal("session with probes disabled closed")
	case <-time.After(100 * time.Millisecond):
	}
	if srv.keepAliveRequests.Load() != before {
		t.Fatal("probe sent with keep-alive disabled")
	}
}

func TestInstallPublicKey(t *testing.T) {
	useTempKnownHosts(t)
	srv := newServer(t, "pw", nil)
	session, err := Connect(t.Context(), Target{Address: srv.addr, Port: srv.port, Username: "dev", Password: "pw"}, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	public := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(srv.hostKey.PublicKey())))
	homeSSH := filepath.Join(srv.testHome, ".ssh")
	if err := os.Mkdir(homeSSH, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(homeSSH, "authorized_keys")
	if err := os.WriteFile(file, []byte("# preserve existing contents"), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := session.InstallPublicKey(t.Context(), public); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(file)
	if err != nil || string(data) != "# preserve existing contents\n"+public+"\n" {
		t.Fatalf("authorized keys %q, %v", data, err)
	}
	restricted := "restrict " + public + " example\n"
	if err := os.WriteFile(file, []byte(restricted), 0600); err != nil {
		t.Fatal(err)
	}
	if err := session.InstallPublicKey(t.Context(), public); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(file)
	if err != nil || string(data) != restricted {
		t.Fatal("restricted key changed", err)
	}
}

func testRelay(conn net.Conn, ch ssh.Channel) {
	defer conn.Close()
	defer ch.Close()
	done := make(chan struct{})
	go func() { io.Copy(ch, conn); ch.CloseWrite(); close(done) }()
	io.Copy(conn, ch)
	conn.(*net.TCPConn).CloseWrite()
	<-done
}

func testRemoteRequest(server *ssh.ServerConn, req *ssh.Request, listeners map[string]net.Listener) {
	var r struct {
		Host string
		Port uint32
	}
	if ssh.Unmarshal(req.Payload, &r) != nil || r.Host != "127.0.0.1" {
		req.Reply(false, nil)
		return
	}
	address := net.JoinHostPort(r.Host, strconv.Itoa(int(r.Port)))
	if req.Type == "cancel-tcpip-forward" {
		ln := listeners[address]
		if ln != nil {
			ln.Close()
			delete(listeners, address)
		}
		req.Reply(ln != nil, nil)
		return
	}
	ln, err := net.Listen("tcp", address)
	if err != nil {
		req.Reply(false, nil)
		return
	}
	listeners[ln.Addr().String()] = ln
	port := uint32(ln.Addr().(*net.TCPAddr).Port)
	req.Reply(true, ssh.Marshal(struct{ Port uint32 }{port}))
	go func() {
		for {
			peer, err := ln.Accept()
			if err != nil {
				return
			}
			origin := peer.RemoteAddr().(*net.TCPAddr)
			msg := struct {
				Host       string
				Port       uint32
				Origin     string
				OriginPort uint32
			}{r.Host, port, origin.IP.String(), uint32(origin.Port)}
			ch, requests, err := server.OpenChannel("forwarded-tcpip", ssh.Marshal(msg))
			if err != nil {
				peer.Close()
				continue
			}
			go ssh.DiscardRequests(requests)
			go testRelay(peer, ch)
		}
	}()
}

func TestForwardLifecycle(t *testing.T) {
	useTempKnownHosts(t)
	srv := newServer(t, "pw", nil)
	session, err := Connect(t.Context(), Target{Address: srv.addr, Port: srv.port, Password: "pw"}, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	origin, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer origin.Close()
	go func() {
		for {
			c, err := origin.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); b, _ := io.ReadAll(c); fmt.Fprintf(c, "received %s", b) }()
		}
	}()
	for _, direction := range []string{"Local", "Remote", "Dynamic"} {
		t.Run(direction, func(t *testing.T) {
			f, err := session.StartForward(t.Context(), direction, "127.0.0.1:0", origin.Addr().String(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Stop()
			c, err := net.Dial("tcp", f.Address)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(3 * time.Second))
			if direction == "Dynamic" {
				c.Write([]byte{5, 1, 0})
				var greeting [2]byte
				if _, err := io.ReadFull(c, greeting[:]); err != nil || greeting != [2]byte{5, 0} {
					t.Fatal("SOCKS greeting", err)
				}
				port := origin.Addr().(*net.TCPAddr).Port
				request := append([]byte{5, 1, 0, 3, 9}, []byte("localhost")...)
				request = binary.BigEndian.AppendUint16(request, uint16(port))
				request = append(request, []byte("hello")...)
				c.Write(request)
				var reply [10]byte
				if _, err := io.ReadFull(c, reply[:]); err != nil || reply[1] != 0 {
					t.Fatalf("SOCKS connect reply %x: %v", reply, err)
				}
			} else {
				c.Write([]byte("hello"))
			}
			c.(*net.TCPConn).CloseWrite()
			got, err := io.ReadAll(c)
			if err != nil || string(got) != "received hello" {
				t.Fatalf("reply %q: %v", got, err)
			}
			pending, err := net.Dial("tcp", f.Address)
			if err != nil {
				t.Fatal(err)
			}
			defer pending.Close()
			f.Stop()
			select {
			case <-f.Done():
			case <-time.After(4 * time.Second):
				t.Fatal("forward did not stop")
			}
			if extra, err := net.DialTimeout("tcp", f.Address, time.Second); err == nil {
				extra.Close()
				t.Fatal("listener survived stop")
			}
			pending.SetReadDeadline(time.Now().Add(time.Second))
			if _, err := pending.Read(make([]byte, 1)); err == nil {
				t.Fatal("active connection survived stop")
			}
		})
	}
	f, err := session.StartForward(t.Context(), "Local", "127.0.0.1:0", origin.Addr().String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	session.Close()
	select {
	case <-f.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("listener survived session")
	}
}

func TestSelectedSSHAgent(t *testing.T) {
	useTempKnownHosts(t)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	srv := newServer(t, "", key)
	target := Target{Address: srv.addr, Port: srv.port, Username: "agent-user", RequireAgent: true}
	t.Setenv("SSH_AUTH_SOCK", "")
	if _, err := Connect(t.Context(), target, 80, 24); err == nil || !strings.Contains(err.Error(), "SSH_AUTH_SOCK") {
		t.Fatalf("missing agent: %v", err)
	}
	// Keep the Unix socket path within the sockaddr_un limit on macOS.
	dir, err := os.MkdirTemp("", "mgt")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket := filepath.Join(dir, "a")
	t.Setenv("SSH_AUTH_SOCK", socket)
	if _, err := Connect(t.Context(), target, 80, 24); err == nil || !strings.Contains(err.Error(), "connect to SSH agent") {
		t.Fatalf("unreachable agent: %v", err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	keys := agent.NewKeyring()
	if err := keys.Add(agent.AddedKey{PrivateKey: priv}); err != nil {
		t.Fatal(err)
	}
	go func() {
		c, err := listener.Accept()
		if err == nil {
			defer c.Close()
			agent.ServeAgent(keys, c)
		}
	}()
	session, err := Connect(t.Context(), target, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	session.Close()
}
