package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"mygoterm/internal/sshx"
	"mygoterm/internal/store"
)

const hostLogin = "Host authentication"
const passwordLogin = "Password"

type credentialDialog struct {
	open, editing, deleting, working, generate bool
	installTab                                 *tab
	installSession                             *sshx.Session
	draft                                      store.Credential
	key, path, secret, err                     string
}

func credentialLabel(c store.Credential) string {
	if c.IsKey {
		return "Key · " + c.Name
	}
	return "Identity · " + c.Name
}

func (a *app) credentialOptions(keysOnly bool) ([]string, map[string]string) {
	first := hostLogin
	if keysOnly {
		first = passwordLogin
	}
	labels := []string{first}
	ids := map[string]string{first: ""}
	for _, item := range a.credentials {
		if keysOnly && !item.IsKey {
			continue
		}
		label := credentialLabel(item)
		labels = append(labels, label)
		ids[label] = item.ID
	}
	return labels, ids
}

func (a *app) credentialByID(id string) (store.Credential, bool) {
	i := slices.IndexFunc(a.credentials, func(c store.Credential) bool { return id != "" && c.ID == id })
	if i < 0 {
		return store.Credential{}, false
	}
	return a.credentials[i], true
}

func (a *app) openCredentials() {
	if a.store == nil {
		a.toast = "The database is not open."
		return
	}
	a.library = &credentialDialog{open: true}
	if err := a.store.RetryCredentialCleanup(context.Background()); err != nil {
		a.library.err = err.Error()
	}
}

func (a *app) editCredential(item store.Credential, generate bool) {
	key := passwordLogin
	if k, ok := a.credentialByID(item.KeyID); ok {
		key = credentialLabel(k)
	}
	a.library = &credentialDialog{open: true, editing: true, draft: item, key: key, generate: generate}
}

func (a *app) chooseLibraryFile(d *credentialDialog) {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.win, Title: "Import a private key", DefaultPath: homeSSH(), ShowHiddenFiles: true})
		a.post(func() {
			if a.library != d || !d.open {
				return
			}
			if err != nil {
				d.err = err.Error()
			} else if len(paths) > 0 {
				d.path = paths[0]
				if d.draft.Name == "" {
					d.draft.Name = filepath.Base(d.path)
				}
			}
		})
	}()
}

func (a *app) saveCredential(d *credentialDialog) {
	if d.working {
		return
	}
	draft := d.draft
	_, keys := a.credentialOptions(true)
	draft.KeyID = keys[d.key]
	path, secret, generate := strings.TrimSpace(d.path), d.secret, d.generate
	d.working = true
	go func() {
		var material []byte
		var err error
		switch {
		case !draft.IsKey:
			if draft.KeyID == "" && secret != "" {
				material = []byte(secret)
			}
		case generate:
			material, draft.PublicKey, err = store.GenerateKey()
		case path != "":
			if tail, ok := strings.CutPrefix(path, "~/"); ok {
				var home string
				home, err = os.UserHomeDir()
				if err == nil {
					path = filepath.Join(home, tail)
				}
			}
			if err == nil {
				var input []byte
				input, err = os.ReadFile(path)
				if err == nil {
					material, draft.PublicKey, err = store.PreparePrivateKey(input, secret)
				}
			}
		case draft.ID == "":
			err = errors.New("choose a private key file")
		}
		if err == nil {
			_, err = a.store.SaveCredential(context.Background(), draft, material)
		}
		a.post(func() {
			a.reload()
			if a.library != d || !d.open {
				if err != nil {
					a.toast = err.Error()
				}
				return
			}
			d.working = false
			if errors.Is(err, store.ErrCredentialCleanup) {
				if a.active < 0 && a.vaultSection == "keychain" {
					a.library = &credentialDialog{}
				} else {
					a.openCredentials()
				}
				a.toast = err.Error()
				return
			}
			if err != nil {
				d.err = err.Error()
				return
			}
			if a.active < 0 && a.vaultSection == "keychain" {
				a.library = &credentialDialog{}
				return
			}
			a.openCredentials()
		})
	}()
}

func (a *app) credentialsView(c *ui.Context) {
	d := a.library
	if d == nil {
		return
	}
	t := c.Theme()
	p := palette(t)
	closeOrList := func() {
		if a.active < 0 && a.vaultSection == "keychain" {
			a.library = &credentialDialog{}
			return
		}
		a.openCredentials()
	}
	ui.Modal(c, &d.open, func() {
		ui.Column(c).Width(480).Gap(14).Children(func() {
			sheetHeader(c, "Keys & identities", "Manage SSH private keys and reusable login profiles in the "+keychainName()+".")
			if d.err != "" {
				ui.Text(c, d.err).FontSize(12).TextColor(t.Danger)
			}
			switch {
			case d.working:
				ui.Row(c).Padding(16).Center().Children(func() { ui.Spinner(c) })
			case d.installTab != nil:
				insetCard(c, "INSTALL PUBLIC KEY", func() {
					ui.Text(c, "Install "+d.draft.Name+" for "+d.installSession.Account()+" on "+d.installTab.host.Address+"?").FontWeight(600)
					ui.Text(c, "This adds the public key to the remote account’s ~/.ssh/authorized_keys.").FontSize(12).TextColor(t.TextMuted)
				})
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, "Cancel").OnClick(closeOrList)
					ui.PrimaryButton(c, "Install public key").OnClick(func() {
						if d.installTab.sess != d.installSession || d.installTab.state != tabConnected {
							d.err = "The SSH session has ended."
							return
						}
						d.working = true
						go func() {
							ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
							defer cancel()
							err := d.installSession.InstallPublicKey(ctx, d.draft.PublicKey)
							a.post(func() {
								if a.library == d {
									closeOrList()
								}
								if err != nil {
									a.toast = err.Error()
								} else {
									a.toast = "Public key installed."
								}
							})
						}()
					})
				})
			case d.deleting:
				ui.Text(c, "Delete “"+d.draft.Name+"”?").FontSize(14).FontWeight(500)
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, "Cancel").OnClick(closeOrList)
					ui.Button(c, "Delete credential").OnClick(func() {
						if err := a.store.DeleteCredential(context.Background(), d.draft.ID); err != nil {
							if errors.Is(err, store.ErrCredentialCleanup) {
								a.reload()
								closeOrList()
								a.toast = err.Error()
								return
							}
							d.err = err.Error()
							return
						}
						a.reload()
						closeOrList()
					})
				})
			case d.editing:
				insetCard(c, "DETAILS", func() {
					ui.Form(c, func() {
						ui.Field(c, "Name", func() { ui.TextInput(c, &d.draft.Name).AutoFocus() })
						if d.draft.IsKey {
							if !d.generate {
								ui.Field(c, "Private key file", func() {
									ui.Row(c).Gap(4).Children(func() {
										ui.TextInput(c, &d.path).Placeholder("~/.ssh/id_ed25519").Grow(1)
										ui.Button(c, "Choose…").OnClick(func() { a.chooseLibraryFile(d) })
									})
								})
								ui.Field(c, "File passphrase", func() { ui.TextInput(c, &d.secret).Password() })
							}
						} else {
							ui.Field(c, "Username", func() { ui.TextInput(c, &d.draft.Username) })
							opts, _ := a.credentialOptions(true)
							ui.Field(c, "Authentication", func() { ui.Select(c, &d.key, opts) })
							if d.key == passwordLogin {
								ui.Field(c, "Password", func() {
									field := ui.TextInput(c, &d.secret).Password()
									if d.draft.ID != "" && d.draft.KeyID == "" {
										field.Placeholder("Leave blank to keep current password")
									}
								})
							}
						}
					})
				})
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, "Cancel").OnClick(closeOrList)
					ui.PrimaryButton(c, "Save credential").OnClick(func() { a.saveCredential(d) })
				})
			default:
				services := c.Services()
				ui.Scroll(c).MaxHeight(300).Children(func() {
					ui.Column(c).Gap(6).Children(func() {
						for _, item := range a.credentials {
							ui.Row(c.Key(item.ID)).Padding(8, 10).Gap(6).Radius(8).Background(p.elevated).Border(1, p.border).AlignItems(ui.Center).Children(func() {
								glyph(c, "key", iconKey, 14, t.Accent)
								ui.Text(c, credentialLabel(item)).FontSize(13).FontWeight(500).Grow(1).SingleLine()
								if item.IsKey {
									if a.active >= 0 && a.active < len(a.tabs) && a.tabs[a.active].sess != nil && a.tabs[a.active].state == tabConnected {
										ui.Button(c, "Install…").OnClick(func() { d.draft = item; d.installTab = a.tabs[a.active]; d.installSession = d.installTab.sess })
									}
									ui.Button(c, "Copy public key").OnClick(func() { services.WriteClipboard(item.PublicKey) })
								}
								ui.Button(c, "Edit").OnClick(func() { a.editCredential(item, false) })
								ui.Button(c, "Delete").OnClick(func() { d.draft = item; d.deleting = true })
							})
						}
					})
				})
				ui.Row(c).Gap(6).Wrap().Children(func() {
					ui.Button(c, "Import key").OnClick(func() { a.editCredential(store.Credential{IsKey: true}, false) })
					ui.Button(c, "Generate Ed25519").OnClick(func() { a.editCredential(store.Credential{IsKey: true}, true) })
					ui.Button(c, "New identity").OnClick(func() { a.editCredential(store.Credential{}, false) })
					ui.Spacer(c)
					ui.PrimaryButton(c, "Done").OnClick(func() { d.open = false })
				})
			}
		})
	})
	if !d.open && a.library == d && !(a.active < 0 && a.vaultSection == "keychain") {
		a.library = nil
	}
}
