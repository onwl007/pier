// Devsshd is a throwaway SSH server for trying MyGoTerm by hand or from
// end-to-end tests: it listens on 127.0.0.1 only, takes one test password,
// and runs a real shell in a pseudo-terminal, with window changes. It can
// be a jump host too, forwarding connections to other loopback ports.
//
//	go run ./tools/devsshd -addr 127.0.0.1:2222 -password test -hostkey /tmp/devsshd_key
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"flag"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"

	"github.com/creack/pty"
	"golang.org/x/crypto/ssh"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:2222", "where to listen (loopback only)")
	password := flag.String("password", "test", "the password it accepts")
	keyPath := flag.String("hostkey", "", "host key file, kept across runs (made when missing)")
	shell := flag.String("shell", "/bin/zsh", "the shell to run")
	flag.Parse()

	host, _, err := net.SplitHostPort(*addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		log.Fatalf("-addr must be a loopback address, not %q", *addr)
	}
	signer := hostKey(*keyPath)
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(m ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if string(pw) == *password {
				return nil, nil
			}
			return nil, os.ErrPermission
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("listening on %s, host key %s", *addr, ssh.FingerprintSHA256(signer.PublicKey()))
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go serve(c, cfg, *shell)
	}
}

func hostKey(path string) ssh.Signer {
	if path != "" {
		if data, err := os.ReadFile(path); err == nil {
			s, err := ssh.ParsePrivateKey(data)
			if err != nil {
				log.Fatal(err)
			}
			return s
		}
	}
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	if path != "" {
		block, err := ssh.MarshalPrivateKey(priv, "")
		if err != nil {
			log.Fatal(err)
		}
		os.WriteFile(path, pem.EncodeToMemory(block), 0o600)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		log.Fatal(err)
	}
	return s
}

func serve(c net.Conn, cfg *ssh.ServerConfig, shell string) {
	sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		log.Printf("%s: %v", c.RemoteAddr(), err)
		return
	}
	log.Printf("%s logged in as %s", c.RemoteAddr(), sc.User())
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() == "direct-tcpip" {
			go forward(nc)
			continue
		}
		if nc.ChannelType() != "session" {
			nc.Reject(ssh.UnknownChannelType, "only sessions")
			continue
		}
		ch, reqs, err := nc.Accept()
		if err != nil {
			continue
		}
		go session(ch, reqs, shell)
	}
}

// forward serves a direct-tcpip channel, as a jump host, to loopback
// addresses only.
func forward(nc ssh.NewChannel) {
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
	if ip := net.ParseIP(req.Host); req.Host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		nc.Reject(ssh.Prohibited, "devsshd forwards to loopback addresses only")
		return
	}
	addr := net.JoinHostPort(req.Host, strconv.Itoa(int(req.Port)))
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		nc.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		conn.Close()
		return
	}
	log.Printf("forwarding to %s", addr)
	go ssh.DiscardRequests(reqs)
	go func() {
		io.Copy(ch, conn)
		ch.CloseWrite()
	}()
	io.Copy(conn, ch)
	conn.Close()
	ch.Close()
}

func session(ch ssh.Channel, reqs <-chan *ssh.Request, shell string) {
	defer ch.Close()
	var (
		mu         sync.Mutex
		f          *os.File
		cols, rows uint32 = 80, 24
		term              = "xterm-256color"
	)
	resize := func() {
		if f != nil {
			pty.Setsize(f, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
		}
	}
	for req := range reqs {
		switch req.Type {
		case "pty-req":
			n := binary.BigEndian.Uint32(req.Payload)
			term = string(req.Payload[4 : 4+n])
			p := req.Payload[4+n:]
			mu.Lock()
			cols, rows = binary.BigEndian.Uint32(p), binary.BigEndian.Uint32(p[4:])
			mu.Unlock()
			req.Reply(true, nil)
		case "window-change":
			mu.Lock()
			cols, rows = binary.BigEndian.Uint32(req.Payload), binary.BigEndian.Uint32(req.Payload[4:])
			resize()
			mu.Unlock()
		case "env":
			req.Reply(true, nil)
		case "shell":
			cmd := exec.Command(shell, "-l")
			cmd.Env = append(os.Environ(), "TERM="+term)
			cmd.Dir, _ = os.UserHomeDir()
			mu.Lock()
			var err error
			f, err = pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
			mu.Unlock()
			if err != nil {
				req.Reply(false, nil)
				return
			}
			req.Reply(true, nil)
			go func() {
				// The client went: hang up its shell.
				io.Copy(f, ch)
				cmd.Process.Signal(syscall.SIGHUP)
				f.Close()
			}()
			go func() {
				io.Copy(ch, f)
				cmd.Wait()
				code := uint32(0)
				if cmd.ProcessState != nil {
					code = uint32(cmd.ProcessState.ExitCode())
				}
				ch.SendRequest("exit-status", false, binary.BigEndian.AppendUint32(nil, code))
				ch.Close()
			}()
		default:
			req.Reply(false, nil)
		}
	}
}
