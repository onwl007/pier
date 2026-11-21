package sshx

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestProxyFirstHop(t *testing.T) {
	for _, scheme := range []string{"http", "socks5"} {
		for _, jump := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/jump=%t", scheme, jump), func(t *testing.T) {
				useTempKnownHosts(t)
				dst := newServer(t, "target", nil)
				target := Target{Address: dst.addr, Port: dst.port, Username: "tester", Password: "target"}
				first := target.addr()
				if jump {
					j := newServer(t, "jump", nil)
					target.Jumps = []Target{{Address: j.addr, Port: j.port, Username: "relay", Password: "jump"}}
					first = target.Jumps[0].addr()
				}
				listener, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer listener.Close()
				target.ProxyURL = scheme + "://" + listener.Addr().String()
				requested := make(chan string, 1)
				go func() {
					c, err := listener.Accept()
					if err != nil {
						return
					}
					defer c.Close()
					var addr string
					if scheme == "http" {
						req, err := http.ReadRequest(bufio.NewReader(c))
						if err != nil || req.Method != http.MethodConnect {
							return
						}
						addr = req.Host
					} else {
						addr, err = socksDestination(c)
						if err != nil {
							return
						}
					}
					requested <- addr
					if addr != first {
						return
					}
					server, err := net.Dial("tcp", first)
					if err != nil {
						return
					}
					defer server.Close()
					if scheme == "http" {
						io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
					} else {
						socksReply(c, 0)
					}
					go func() { io.Copy(server, c); server.Close() }()
					io.Copy(c, server)
				}()
				ctx := t.Context()
				s, err := Connect(ctx, target, 80, 24)
				if err != nil {
					t.Fatal(err)
				}
				defer s.Close()
				readUntil(t, s, "pty 80x24")
				select {
				case addr := <-requested:
					if addr != first {
						t.Fatal(addr)
					}
				case <-time.After(time.Second):
					t.Fatal("bypassed first-hop proxy")
				}
			})
		}
	}
}

func TestProxyURLValidation(t *testing.T) {
	for _, s := range []string{"https://localhost:80", "socks5://user:pw@localhost:1080", "http://localhost", "http://localhost:65536", "http://example:80/path"} {
		if _, err := ParseProxy(s); err == nil {
			t.Fatalf("accepted %q", s)
		}
	}
}

func TestHTTPProxyRefusalAndCancellation(t *testing.T) {
	for _, cancelRequest := range []bool{false, true} {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan error, 1)
		go func() {
			conn, err := firstHop(ctx, "target.example:22", "http://"+ln.Addr().String())
			if conn != nil {
				conn.Close()
			}
			result <- err
		}()
		peer, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := http.ReadRequest(bufio.NewReader(peer)); err != nil {
			t.Fatal(err)
		}
		if cancelRequest {
			cancel()
		} else {
			io.WriteString(peer, "HTTP/1.1 407 Proxy Authentication Required\r\nContent-Length: 0\r\n\r\n")
		}
		select {
		case err := <-result:
			if err == nil || (!cancelRequest && !strings.Contains(err.Error(), "407")) {
				t.Fatal("unexpected result", err)
			}
		case <-time.After(time.Second):
			t.Fatal("proxy negotiation did not finish")
		}
		cancel()
		peer.Close()
		ln.Close()
	}
}
