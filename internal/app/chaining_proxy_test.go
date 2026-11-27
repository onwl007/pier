package app

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"pier/internal/sshx"
	"pier/internal/store"
)

func TestMultiStepHostChainingAndReusableProxiesUI(t *testing.T) {
	a, tt := newTestApp(t)
	ctx := t.Context()
	posted := make(chan func(), 16)
	a.postFn = func(fn func()) { posted <- fn }

	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
	}
	wait := func() {
		t.Helper()
		select {
		case fn := <-posted:
			fn()
			tt.Frame()
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for async callback")
		}
	}

	// 1. Create a reusable authenticated HTTP proxy in Vault -> Proxies.
	a.selectVaultSection("proxies")
	tt.Frame()
	if !tt.HasText("No saved proxies yet.") {
		t.Fatalf("expected empty proxies view: %q", tt.Texts())
	}
	click("New proxy")
	tt.Type("CorpGateway")
	click("HTTP")
	a.proxyLibrary.draft.Address = "10.99.0.1"
	a.proxyLibrary.port = "3128"
	a.proxyLibrary.draft.Username = "corpuser"
	a.proxyLibrary.secret = "corppass!"
	tt.Frame()
	click("Save proxy")
	wait()

	if len(a.proxies) != 1 || a.proxies[0].Protocol != "http" || !a.proxies[0].HasPassword {
		t.Fatalf("unexpected saved proxy: %+v", a.proxies)
	}
	corpProxy := a.proxies[0]
	if !tt.HasText("AUTH") || !tt.HasText("HTTP · 10.99.0.1:3128 · corpuser") {
		t.Fatalf("proxy card missing AUTH badge or endpoint: %q", tt.Texts())
	}

	// Verify password reveal in Edit proxy dialog.
	a.editProxy(corpProxy)
	tt.Frame()
	click("Show")
	if !a.proxyLibrary.revealPassword || a.proxyLibrary.secret != "corppass!" {
		t.Fatalf("expected revealed proxy password, got %+v", a.proxyLibrary)
	}
	click("Cancel")

	// 2. Create three hosts: BastionA, BastionX, and SharedMid (SharedMid stays direct!).
	bastionA, err := a.store.Save(ctx, store.Host{Label: "bastion-a", Address: "198.51.100.1", Username: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	bastionX, err := a.store.Save(ctx, store.Host{Label: "bastion-x", Address: "198.51.100.2", Username: "ops"})
	if err != nil {
		t.Fatal(err)
	}
	sharedMid, err := a.store.Save(ctx, store.Host{Label: "shared-mid", Address: "10.10.0.1", Username: "relay"})
	if err != nil {
		t.Fatal(err)
	}
	targetC, err := a.store.Save(ctx, store.Host{Label: "app-c", Address: "10.20.0.5", Username: "deploy"})
	if err != nil {
		t.Fatal(err)
	}
	a.reload()

	// Edit targetC in the Host Form to build multi-step chain [bastion-a, shared-mid] WITHOUT touching shared-mid!
	a.selectVaultSection("")
	a.editHost(targetC)
	tt.Frame()
	click(noJump)
	click("bastion-a (ops@198.51.100.1)")
	click("+ Chain")
	a.form.nextStep = "shared-mid (relay@10.10.0.1)"
	tt.Frame()
	click("Add step")
	if len(a.form.chain) != 2 || a.form.chain[0] != bastionA.ID || a.form.chain[1] != sharedMid.ID {
		t.Fatalf("unexpected form chain: %+v", a.form.chain)
	}
	// Select saved proxy CorpGateway and enable Mid-chain proxy (ProxyViaJump).
	a.form.proxyChoice = a.proxyLabelFor(a.msg(nil), corpProxy)
	a.form.proxyViaJump = true
	tt.Frame()
	click("Save")

	savedC, _ := a.hostByID(targetC.ID)
	savedMid, _ := a.hostByID(sharedMid.ID)
	if savedMid.JumpID != "" {
		t.Fatalf("shared intermediate host was mutated: %+v", savedMid)
	}
	if savedC.JumpID != bastionA.ID+","+sharedMid.ID || savedC.ProxyID != corpProxy.ID || !savedC.ProxyViaJump {
		t.Fatalf("unexpected saved targetC: %+v", savedC)
	}
	if r := a.route(savedC); r != "bastion-a → shared-mid → app-c" {
		t.Fatalf("unexpected route for app-c: %q", r)
	}

	// Another host targetD can chain [bastion-x, shared-mid] simultaneously without conflict!
	targetD, err := a.store.Save(ctx, store.Host{
		Label:    "app-d",
		Address:  "10.20.0.6",
		Username: "deploy",
		JumpID:   store.JoinJumpIDs([]string{bastionX.ID, sharedMid.ID}),
	})
	if err != nil {
		t.Fatal(err)
	}
	a.reload()
	if r := a.route(targetD); r != "bastion-x → shared-mid → app-d" {
		t.Fatalf("unexpected route for app-d: %q", r)
	}
	if cfg := a.formatSSHConfigBlock(savedC); !strings.Contains(cfg, "ProxyJump ops@198.51.100.1,relay@10.10.0.1") {
		t.Fatalf("SSH config export missing multi-hop ProxyJump:\n%s", cfg)
	}

	// 3. Group-level multi-step jump chain + Default proxy inheritance + Direct override + DeleteProxy protection.
	if err := a.store.DeleteProxy(ctx, corpProxy.ID); err == nil {
		t.Fatal("expected DeleteProxy to fail while referenced by app-c")
	}
	grp, err := a.store.SaveGroup(ctx, store.Group{
		Name:    "PrivateCloud",
		JumpID:  store.JoinJumpIDs([]string{bastionA.ID, sharedMid.ID}),
		ProxyID: corpProxy.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	inheritedHost, err := a.store.Save(ctx, store.Host{Label: "worker-1", Address: "10.30.0.9", GroupID: grp.ID})
	if err != nil {
		t.Fatal(err)
	}
	directOverrideHost, err := a.store.Save(ctx, store.Host{
		Label:    "worker-direct",
		Address:  "10.30.0.10",
		GroupID:  grp.ID,
		JumpID:   store.DirectJump,
		ProxyURL: store.DirectProxy,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.reload()

	effWorker, hops, err := a.groups.Route(a.hosts, inheritedHost)
	if err != nil || len(hops) != 2 || hops[0].ID != bastionA.ID || hops[1].ID != sharedMid.ID || effWorker.ProxyID != corpProxy.ID {
		t.Fatalf("group multi-step chain & proxy inheritance failed: eff=%+v hops=%+v err=%v", effWorker, hops, err)
	}
	effDirect, directHops, err := a.groups.Route(a.hosts, directOverrideHost)
	if err != nil || len(directHops) != 0 || effDirect.ProxyID != "" || effDirect.ProxyURL != "" {
		t.Fatalf("direct override failed: eff=%+v hops=%+v err=%v", effDirect, directHops, err)
	}

	// Inspector shows inherited route & proxy provenance.
	a.selected = inheritedHost.ID
	tt.Frame()
	if !tt.HasText("Via bastion-a → shared-mid → worker-1") || !tt.HasText("HTTP · CorpGateway (10.99.0.1:3128)") {
		t.Fatalf("inspector missing inherited chain or proxy: %q", tt.Texts())
	}

	// 4. Folder Sync & Backup round-trip preserve Proxies + secrets + multi-step chains + ProxyViaJump!
	syncDir := t.TempDir()
	if _, err := a.store.SyncFolder(ctx, syncDir, "sync-secret"); err != nil {
		t.Fatal(err)
	}
	peerDB, err := store.OpenAt(ctx, filepath.Join(t.TempDir(), "peer.db"), &store.MemorySecrets{})
	if err != nil {
		t.Fatal(err)
	}
	defer peerDB.Close()
	if _, err := peerDB.SyncFolder(ctx, syncDir, "sync-secret"); err != nil {
		t.Fatal(err)
	}
	peerURL, peerUser, peerPW, err := peerDB.ProxyLogin(ctx, corpProxy.ID)
	if err != nil || peerURL != "http://10.99.0.1:3128" || peerUser != "corpuser" || peerPW != "corppass!" {
		t.Fatalf("synced proxy login mismatch: url=%q user=%q pw=%q err=%v", peerURL, peerUser, peerPW, err)
	}
}

// TestAuthenticatedFirstHopHTTPAndMidChainSOCKS5WithEndToEndProbe verifies:
// Local -> Auth HTTP CONNECT Proxy -> SSH Bastion -> Mid-Chain Auth SOCKS5 Proxy (RFC 1929) -> SSH Target,
// plus end-to-end ProbeHost detecting when the final target goes down behind live bastions/proxies!
func TestAuthenticatedFirstHopHTTPAndMidChainSOCKS5WithEndToEndProbe(t *testing.T) {
	a, _ := newTestApp(t)
	ctx := t.Context()
	posted := make(chan func(), 32)
	a.postFn = func(fn func()) { posted <- fn }

	oldKH := sshx.KnownHostsPath
	khPath := filepath.Join(t.TempDir(), "known_hosts")
	sshx.KnownHostsPath = func() string { return khPath }
	defer func() { sshx.KnownHostsPath = oldKH }()
	t.Setenv("SSH_AUTH_SOCK", "")

	newSSHServer := func(expectedUser, expectedPW string) (net.Listener, string, int) {
		t.Helper()
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		signer, err := ssh.NewSignerFromKey(priv)
		if err != nil {
			t.Fatal(err)
		}
		cfg := &ssh.ServerConfig{
			PasswordCallback: func(meta ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
				if meta.User() == expectedUser && string(pw) == expectedPW {
					return nil, nil
				}
				return nil, os.ErrPermission
			},
		}
		cfg.AddHostKey(signer)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			for {
				raw, err := ln.Accept()
				if err != nil {
					return
				}
				conn, chans, reqs, err := ssh.NewServerConn(raw, cfg)
				if err != nil {
					raw.Close()
					continue
				}
				go ssh.DiscardRequests(reqs)
				go func() {
					defer conn.Close()
					for nc := range chans {
						switch nc.ChannelType() {
						case "direct-tcpip":
							var payload struct {
								Host       string
								Port       uint32
								OriginHost string
								OriginPort uint32
							}
							if err := ssh.Unmarshal(nc.ExtraData(), &payload); err != nil {
								nc.Reject(ssh.Prohibited, "bad payload")
								continue
							}
							dst, err := net.Dial("tcp", net.JoinHostPort(payload.Host, strconv.Itoa(int(payload.Port))))
							if err != nil {
								nc.Reject(ssh.ConnectionFailed, err.Error())
								continue
							}
							ch, chReqs, err := nc.Accept()
							if err != nil {
								dst.Close()
								continue
							}
							go ssh.DiscardRequests(chReqs)
							go func() {
								defer dst.Close()
								defer ch.Close()
								go func() { io.Copy(dst, ch); dst.Close() }()
								io.Copy(ch, dst)
							}()
						case "session":
							ch, chReqs, err := nc.Accept()
							if err != nil {
								continue
							}
							go func() {
								defer ch.Close()
								for req := range chReqs {
									if req.WantReply {
										req.Reply(true, nil)
									}
									if req.Type == "shell" {
										io.WriteString(ch, "hybrid-chain-ready\r\n")
										ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
										return
									}
								}
							}()
						default:
							nc.Reject(ssh.UnknownChannelType, "unsupported")
						}
					}
				}()
			}
		}()
		tcpAddr := ln.Addr().(*net.TCPAddr)
		return ln, "127.0.0.1", tcpAddr.Port
	}

	bastionLn, bastionHost, bastionPort := newSSHServer("bastionuser", "bastionpw")
	defer bastionLn.Close()
	targetLn, targetHost, targetPort := newSSHServer("targetuser", "targetpw")
	defer targetLn.Close()

	// Start mock HTTP CONNECT proxy requiring Basic auth "httpuser:httppass".
	httpProxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer httpProxyLn.Close()
	wantAuthHeader := "Basic " + base64.StdEncoding.EncodeToString([]byte("httpuser:httppass"))
	go func() {
		for {
			c, err := httpProxyLn.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				req, err := http.ReadRequest(br)
				if err != nil || req.Method != http.MethodConnect {
					return
				}
				if req.Header.Get("Proxy-Authorization") != wantAuthHeader {
					io.WriteString(c, "HTTP/1.1 407 Proxy Authentication Required\r\nContent-Length: 0\r\n\r\n")
					return
				}
				up, err := net.Dial("tcp", req.Host)
				if err != nil {
					io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
					return
				}
				defer up.Close()
				io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
				go func() { io.Copy(up, br); up.Close() }()
				io.Copy(c, up)
			}()
		}
	}()

	// Start mock SOCKS5 proxy requiring RFC 1929 username/password "socksuser:sockspass".
	socksProxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer socksProxyLn.Close()
	go func() {
		for {
			c, err := socksProxyLn.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				var hdr [2]byte
				if _, err := io.ReadFull(c, hdr[:]); err != nil || hdr[0] != 5 {
					return
				}
				methods := make([]byte, int(hdr[1]))
				if _, err := io.ReadFull(c, methods); err != nil {
					return
				}
				// Select RFC 1929 username/password auth (0x02).
				if _, err := c.Write([]byte{5, 2}); err != nil {
					return
				}
				var verUlen [2]byte
				if _, err := io.ReadFull(c, verUlen[:]); err != nil || verUlen[0] != 1 {
					return
				}
				uBytes := make([]byte, int(verUlen[1]))
				if _, err := io.ReadFull(c, uBytes); err != nil {
					return
				}
				var plen [1]byte
				if _, err := io.ReadFull(c, plen[:]); err != nil {
					return
				}
				pBytes := make([]byte, int(plen[0]))
				if _, err := io.ReadFull(c, pBytes); err != nil {
					return
				}
				if string(uBytes) != "socksuser" || string(pBytes) != "sockspass" {
					c.Write([]byte{1, 1})
					return
				}
				c.Write([]byte{1, 0})

				// Read CONNECT request.
				var reqHdr [4]byte
				if _, err := io.ReadFull(c, reqHdr[:]); err != nil || reqHdr[0] != 5 || reqHdr[1] != 1 {
					return
				}
				var dstHost string
				switch reqHdr[3] {
				case 1:
					var ip [4]byte
					if _, err := io.ReadFull(c, ip[:]); err != nil {
						return
					}
					dstHost = net.IP(ip[:]).String()
				case 3:
					var n [1]byte
					if _, err := io.ReadFull(c, n[:]); err != nil {
						return
					}
					b := make([]byte, int(n[0]))
					if _, err := io.ReadFull(c, b); err != nil {
						return
					}
					dstHost = string(b)
				default:
					return
				}
				var portBuf [2]byte
				if _, err := io.ReadFull(c, portBuf[:]); err != nil {
					return
				}
				dstPort := int(portBuf[0])<<8 | int(portBuf[1])
				up, err := net.Dial("tcp", net.JoinHostPort(dstHost, strconv.Itoa(dstPort)))
				if err != nil {
					c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
					return
				}
				defer up.Close()
				c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
				go func() { io.Copy(up, c); up.Close() }()
				io.Copy(c, up)
			}()
		}
	}()

	httpPW := "httppass"
	firstHopProxy, err := a.store.SaveProxy(ctx, store.Proxy{
		Name:     "EdgeHTTP",
		Protocol: "http",
		Address:  "127.0.0.1",
		Port:     httpProxyLn.Addr().(*net.TCPAddr).Port,
		Username: "httpuser",
	}, &httpPW)
	if err != nil {
		t.Fatal(err)
	}
	socksPW := "sockspass"
	midChainProxy, err := a.store.SaveProxy(ctx, store.Proxy{
		Name:     "InnerSOCKS",
		Protocol: "socks5",
		Address:  "127.0.0.1",
		Port:     socksProxyLn.Addr().(*net.TCPAddr).Port,
		Username: "socksuser",
	}, &socksPW)
	if err != nil {
		t.Fatal(err)
	}

	bastionPW := "bastionpw"
	bastionRec, err := a.store.SaveHostWithSecret(ctx, store.Host{
		Label:    "edge-bastion",
		Address:  bastionHost,
		Port:     bastionPort,
		Username: "bastionuser",
		Auth:     store.AuthPassword,
		ProxyID:  firstHopProxy.ID,
	}, &bastionPW)
	if err != nil {
		t.Fatal(err)
	}
	targetPW := "targetpw"
	targetRec, err := a.store.SaveHostWithSecret(ctx, store.Host{
		Label:        "deep-target",
		Address:      targetHost,
		Port:         targetPort,
		Username:     "targetuser",
		Auth:         store.AuthPassword,
		JumpID:       bastionRec.ID,
		ProxyID:      midChainProxy.ID,
		ProxyViaJump: true,
	}, &targetPW)
	if err != nil {
		t.Fatal(err)
	}
	a.reload()

	// 1. End-to-end ProbeHost succeeds when target is up!
	a.probeHost(targetRec)
	select {
	case fn := <-posted:
		fn()
	case <-time.After(6 * time.Second):
		t.Fatal("end-to-end probe timed out")
	}
	if pr := a.probes[targetRec.ID]; pr == nil || !pr.done || !pr.ok {
		t.Fatalf("expected end-to-end probe OK, got %+v", pr)
	}

	// 2. Full SSH session connects through Auth HTTP Proxy -> SSH Bastion -> Mid-Chain Auth SOCKS5 Proxy -> SSH Target!
	a.connect(targetRec)
	tb := a.tabs[0]
	defer tb.close()
	deadline := time.NewTimer(6 * time.Second)
	defer deadline.Stop()
	for tb.state != tabConnected && tb.state != tabClosed {
		select {
		case fn := <-posted:
			fn()
			if tb.ask != nil {
				tb.answerHostKey(true)
			}
		case <-deadline.C:
			t.Fatalf("hybrid chain session timed out in state %v err=%q", tb.state, tb.err)
		}
	}
	for deadline2 := time.Now().Add(2 * time.Second); !strings.Contains(tb.term.Text(), "hybrid-chain-ready"); time.Sleep(2 * time.Millisecond) {
		select {
		case fn := <-posted:
			fn()
		default:
		}
		if time.Now().After(deadline2) {
			t.Fatalf("missing terminal output over hybrid chain: %q", tb.term.Text())
		}
	}
	tb.close()

	// Drain any pending exit callbacks from the closed tab.
	for len(posted) > 0 {
		(<-posted)()
	}

	// 3. Shut down ONLY the final target server (keeping HTTP proxy, SSH bastion, and SOCKS5 proxy alive!)
	// and verify ProbeHost accurately detects that the final target is unreachable!
	targetLn.Close()
	a.probeHost(targetRec)
	for a.probes[targetRec.ID].checking {
		select {
		case fn := <-posted:
			fn()
		case <-time.After(6 * time.Second):
			t.Fatal("end-to-end unreachable probe timed out")
		}
	}
	if pr := a.probes[targetRec.ID]; pr.ok || pr.err == "" {
		t.Fatalf("expected probe to report unreachable when final target is down, got %+v", pr)
	}
}
