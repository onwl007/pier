package app

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"pier/internal/sshx"
	"pier/internal/store"
)

func TestKeychainPasteExportRevealAndMultiAlgoUI(t *testing.T) {
	a, tt := newTestApp(t)
	ctx := t.Context()
	posted := make(chan func(), 16)
	a.postFn = func(f func()) { posted <- f }

	click := func(name string) {
		t.Helper()
		if err := tt.Click(name); err != nil {
			t.Fatalf("click %q: %v", name, err)
		}
	}
	wait := func() {
		t.Helper()
		select {
		case f := <-posted:
			f()
			tt.Frame()
		case <-time.After(6 * time.Second):
			t.Fatal("async keychain action timed out")
		}
	}

	// 1. Generate an ECDSA P-256 key from the Vault Keychain view.
	a.selectVaultSection("keychain")
	tt.Frame()
	click("Generate key")
	tt.Type("Staging ECDSA")
	a.library.keyAlgo = "ECDSA P-256"
	tt.Frame()
	click("Save credential")
	wait()
	if len(a.credentials) != 1 || !strings.HasPrefix(a.credentials[0].PublicKey, "ecdsa-sha2-nistp256 ") {
		t.Fatalf("expected ECDSA P-256 key, got %+v", a.credentials)
	}
	if !tt.HasText("Private Key · ECDSA P-256") {
		t.Fatalf("expected algorithm label on keychain card: %q", tt.Texts())
	}

	// 2. Import an encrypted PEM private key via Paste PEM mode + attach an OpenSSH Certificate!
	_, userPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	encBlock, err := ssh.MarshalPrivateKeyWithPassphrase(userPriv, " pasted", []byte("pem-pass"))
	if err != nil {
		t.Fatal(err)
	}
	pastedPEM := string(pem.EncodeToMemory(encBlock))

	_, caPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caSigner, err := ssh.NewSignerFromKey(caPriv)
	if err != nil {
		t.Fatal(err)
	}
	userSigner, err := ssh.NewSignerFromKey(userPriv)
	if err != nil {
		t.Fatal(err)
	}
	cert := &ssh.Certificate{
		Key:             userSigner.PublicKey(),
		Serial:          42,
		CertType:        ssh.UserCert,
		KeyId:           "ops-cert",
		ValidPrincipals: []string{"ops"},
		ValidAfter:      uint64(time.Now().Add(-time.Hour).Unix()),
		ValidBefore:     uint64(time.Now().Add(time.Hour).Unix()),
	}
	if err := cert.SignCert(rand.Reader, caSigner); err != nil {
		t.Fatal(err)
	}
	certAuthorized := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(cert)))

	click("Import key")
	tt.Type("CertKey")
	click("Paste PEM")
	a.library.pemText = pastedPEM
	a.library.secret = "pem-pass"
	a.library.draft.Certificate = certAuthorized
	tt.Frame()
	click("Save credential")
	wait()
	certCred, ok := a.credentialByID(a.credentials[0].ID)
	if !ok || certCred.Name != "CertKey" {
		certCred, _ = a.credentialByID(a.credentials[1].ID)
	}
	if certCred.Certificate == "" || !tt.HasText("CERT") {
		t.Fatalf("expected CERT badge and saved certificate: %+v / %q", certCred, tt.Texts())
	}
	_, _, certSigner, err := a.store.CredentialLogin(ctx, certCred.ID)
	if err != nil || !strings.Contains(certSigner.PublicKey().Type(), "-cert-v01@openssh.com") {
		t.Fatalf("expected ssh certificate signer, got %v (err=%v)", certSigner, err)
	}

	// 3. Export private key to a 0600 file and copy PEM to clipboard.
	exportDest := filepath.Join(t.TempDir(), "exported_id_ed25519")
	a.openExportKey(certCred)
	tt.Frame()
	click("Copy PEM")
	if !strings.Contains(tt.Clipboard(), "BEGIN OPENSSH PRIVATE KEY") {
		t.Fatalf("expected private key PEM in clipboard, got %q", tt.Clipboard())
	}
	a.openExportKey(certCred)
	a.library.exportPath = exportDest
	tt.Frame()
	click("Save key file")
	wait()
	info, err := os.Stat(exportDest)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected exported 0600 key file, stat=%v err=%v", info, err)
	}

	// 4. Create a password Identity, Copy password from card, and Reveal password in Edit dialog.
	click("New identity")
	tt.Type("SharedDB")
	a.library.draft.Username = "dbadmin"
	a.library.secret = "s3cr3t-pw!"
	tt.Frame()
	click("Save credential")
	wait()

	var pwIdent store.Credential
	for _, c := range a.credentials {
		if c.Name == "SharedDB" {
			pwIdent = c
		}
	}
	click("Copy password")
	if tt.Clipboard() != "s3cr3t-pw!" {
		t.Fatalf("expected copied password, got %q", tt.Clipboard())
	}
	a.editCredential(pwIdent, false)
	tt.Frame()
	if a.library.revealPassword || a.library.secret != "" {
		t.Fatal("password should start masked and unloaded")
	}
	click("Show")
	if !a.library.revealPassword || a.library.secret != "s3cr3t-pw!" {
		t.Fatalf("reveal did not load saved password: %+v", a.library)
	}
	click("Hide")
	if a.library.revealPassword {
		t.Fatal("Hide did not re-mask password")
	}
	click("Cancel")

	// 5. Bind Group to Keychain Identity, verify inheritance, inspector provenance, and in-use delete guard.
	grp, err := a.store.SaveGroup(ctx, store.Group{Name: "Databases", CredentialID: pwIdent.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.store.DeleteCredential(ctx, pwIdent.ID); err == nil {
		t.Fatal("expected DeleteCredential to refuse deleting a credential referenced by a group")
	}
	dbHost, err := a.store.Save(ctx, store.Host{Label: "pg-primary", Address: "10.20.0.5", GroupID: grp.ID, Auth: store.AuthGroup, ForwardAgent: true})
	if err != nil {
		t.Fatal(err)
	}
	a.reload()
	eff := a.effectiveHost(dbHost)
	if eff.Auth != store.AuthCredential || eff.CredentialID != pwIdent.ID || eff.Username != "dbadmin" {
		t.Fatalf("group credential inheritance failed: %+v", eff)
	}
	a.selectVaultSection("")
	a.selected = dbHost.ID
	tt.Frame()
	if !tt.HasText("dbadmin@10.20.0.5") || !tt.HasText("Identity · SharedDB") || !tt.HasText("Enabled (-A)") {
		t.Fatalf("inspector missing inherited group identity or agent forwarding: %q", tt.Texts())
	}
	if cfg := a.formatSSHConfigBlock(dbHost); !strings.Contains(cfg, "ForwardAgent yes") || !strings.Contains(cfg, "User dbadmin") {
		t.Fatalf("unexpected exported SSH config:\n%s", cfg)
	}

	// Backup and restore round-trip preserves Group.CredentialID, Credential.Certificate, and Host.ForwardAgent!
	backupPath := filepath.Join(t.TempDir(), "full.pierbackup")
	if err := a.store.ExportBackup(ctx, backupPath, "vault-pass"); err != nil {
		t.Fatal(err)
	}
	destDB, err := store.OpenAt(ctx, filepath.Join(t.TempDir(), "restored.db"), &store.MemorySecrets{})
	if err != nil {
		t.Fatal(err)
	}
	defer destDB.Close()
	if _, err := destDB.ImportBackup(ctx, backupPath, "vault-pass"); err != nil {
		t.Fatal(err)
	}
	restoredGroups, err := destDB.Groups(ctx)
	if err != nil || restoredGroups[grp.ID].CredentialID != pwIdent.ID {
		t.Fatalf("restored group lost CredentialID: %+v (err=%v)", restoredGroups, err)
	}
	restoredHosts, err := destDB.Hosts(ctx)
	if err != nil || len(restoredHosts) != 1 || !restoredHosts[0].ForwardAgent {
		t.Fatalf("restored host lost ForwardAgent: %+v (err=%v)", restoredHosts, err)
	}
}

func TestInstallKeyToSavedHostAndForwardKeychainAgent(t *testing.T) {
	a, tt := newTestApp(t)
	ctx := t.Context()
	posted := make(chan func(), 16)
	a.postFn = func(f func()) { posted <- f }

	oldKH := sshx.KnownHostsPath
	khPath := filepath.Join(t.TempDir(), "known_hosts")
	sshx.KnownHostsPath = func() string { return khPath }
	defer func() { sshx.KnownHostsPath = oldKH }()
	t.Setenv("SSH_AUTH_SOCK", "")

	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}

	var installedAuthorized atomic.Value
	installedAuthorized.Store("")
	var forwardedKeyCount atomic.Int32
	var readOnlyRejected atomic.Bool

	srvCfg := &ssh.ServerConfig{
		PasswordCallback: func(meta ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if meta.User() == "ubuntu" && string(pw) == "bootstrap-pw" {
				return nil, nil
			}
			return nil, os.ErrPermission
		},
		PublicKeyCallback: func(meta ssh.ConnMetadata, pub ssh.PublicKey) (*ssh.Permissions, error) {
			raw := installedAuthorized.Load().(string)
			if raw == "" {
				return nil, os.ErrPermission
			}
			want, _, _, _, err := ssh.ParseAuthorizedKey([]byte(raw))
			if err == nil && meta.User() == "ubuntu" && bytes.Equal(want.Marshal(), pub.Marshal()) {
				return nil, nil
			}
			return nil, os.ErrPermission
		},
	}
	srvCfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	agentVerified := make(chan struct{}, 1)
	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			conn, chans, reqs, err := ssh.NewServerConn(raw, srvCfg)
			if err != nil {
				raw.Close()
				continue
			}
			go ssh.DiscardRequests(reqs)
			go func() {
				defer conn.Close()
				for nc := range chans {
					if nc.ChannelType() != "session" {
						nc.Reject(ssh.UnknownChannelType, "unsupported")
						continue
					}
					ch, requests, err := nc.Accept()
					if err != nil {
						return
					}
					go func() {
						defer ch.Close()
						var agentForwardRequested bool
						for req := range requests {
							switch req.Type {
							case "auth-agent-req@openssh.com":
								agentForwardRequested = true
								if req.WantReply {
									req.Reply(true, nil)
								}
							case "pty-req", "env", "window-change":
								if req.WantReply {
									req.Reply(true, nil)
								}
							case "exec":
								if req.WantReply {
									req.Reply(true, nil)
								}
								data, _ := io.ReadAll(ch)
								installedAuthorized.Store(strings.TrimSpace(string(data)))
								ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
								return
							case "shell":
								if req.WantReply {
									req.Reply(true, nil)
								}
								if agentForwardRequested {
									agCh, agReqs, err := conn.OpenChannel("auth-agent@openssh.com", nil)
									if err == nil {
										go ssh.DiscardRequests(agReqs)
										agClient := agent.NewClient(agCh)
										keys, listErr := agClient.List()
										if listErr == nil {
											forwardedKeyCount.Store(int32(len(keys)))
											if len(keys) > 0 {
												if _, signErr := agClient.Sign(keys[0], []byte("challenge")); signErr == nil {
													if agClient.RemoveAll() != nil {
														readOnlyRejected.Store(true)
													}
													select {
													case agentVerified <- struct{}{}:
													default:
													}
												}
											}
										}
										agCh.Close()
									}
								}
								io.WriteString(ch, "agent-ok\r\n")
								ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
								return
							default:
								if req.WantReply {
									req.Reply(false, nil)
								}
							}
						}
					}()
				}
			}()
		}
	}()

	priv, pub, err := store.GenerateKeyWithAlgorithm(store.KeyAlgoEd25519)
	if err != nil {
		t.Fatal(err)
	}
	keyCred, err := a.store.SaveCredential(ctx, store.Credential{Name: "DeployKey", IsKey: true, PublicKey: pub}, priv)
	if err != nil {
		t.Fatal(err)
	}
	savedHost, err := a.store.Save(ctx, store.Host{
		Label:        "prod-node",
		Address:      "127.0.0.1",
		Port:         ln.Addr().(*net.TCPAddr).Port,
		Username:     "ubuntu",
		Auth:         store.AuthPassword,
		ForwardAgent: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.reload()

	// Push DeployKey directly from Vault Keychain to prod-node using one-time password, and switch prod-node to DeployKey!
	a.selectVaultSection("keychain")
	tt.Frame()
	if err := tt.Click("Install…"); err != nil {
		t.Fatal(err)
	}
	if !a.library.installing || !a.library.installUseForHost {
		t.Fatalf("expected install modal with auto-switch enabled: %+v", a.library)
	}
	a.library.installPassword = "bootstrap-pw"
	tt.Frame()
	if err := tt.Click("Install public key"); err != nil {
		t.Fatal(err)
	}
	select {
	case f := <-posted:
		f()
		tt.Frame()
	case <-time.After(6 * time.Second):
		t.Fatal("install public key to saved host timed out")
	}
	if a.library.err != "" {
		t.Fatalf("install public key failed: %s", a.library.err)
	}
	updatedHost, ok := a.hostByID(savedHost.ID)
	if !ok || updatedHost.Auth != store.AuthCredential || updatedHost.CredentialID != keyCred.ID {
		t.Fatalf("host did not switch to installed key credential: %+v", updatedHost)
	}

	// Now connect to prod-node WITHOUT any password (authenticating with DeployKey) and verify SSH Agent Forwarding (-A)!
	a.connect(updatedHost)
	tb := a.tabs[0]
	defer tb.close()
	deadline := time.NewTimer(6 * time.Second)
	defer deadline.Stop()
	verified := false
	for !verified {
		select {
		case f := <-posted:
			f()
		case <-agentVerified:
			verified = true
		case <-deadline.C:
			t.Fatalf("timed out waiting for forwarded keychain agent (tab state=%v err=%q)", tb.state, tb.err)
		}
	}
	if forwardedKeyCount.Load() != 1 || !readOnlyRejected.Load() {
		t.Fatalf("expected 1 forwarded key and read-only enforcement, got keys=%d readOnly=%v", forwardedKeyCount.Load(), readOnlyRejected.Load())
	}
}
