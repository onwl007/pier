package sshx

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// server is an SSH server that echoes what the shell is sent, and reports
// window changes as "size COLSxROWS" lines.
type server struct {
	addr     string
	port     int
	password string
	key      ssh.PublicKey // the client key it accepts
	hostKey  ssh.Signer
}

func newServer(t *testing.T, password string, clientKey ssh.PublicKey) *server {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	hostKey, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	s := &server{password: password, key: clientKey, hostKey: hostKey}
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
	_, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		ch, reqs, err := nc.Accept()
		if err != nil {
			continue
		}
		go func() {
			for req := range reqs {
				switch req.Type {
				case "pty-req":
					// string term, uint32 cols, uint32 rows, …
					n := binary.BigEndian.Uint32(req.Payload)
					p := req.Payload[4+n:]
					fmt.Fprintf(ch, "pty %dx%d\r\n", binary.BigEndian.Uint32(p), binary.BigEndian.Uint32(p[4:]))
					req.Reply(true, nil)
				case "window-change":
					fmt.Fprintf(ch, "size %dx%d\r\n", binary.BigEndian.Uint32(req.Payload), binary.BigEndian.Uint32(req.Payload[4:]))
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
	if err == nil || !strings.Contains(err.Error(), "HOST KEY CHANGED") {
		t.Fatalf("changed key: %v", err)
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
