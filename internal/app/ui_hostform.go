package app

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"mygoterm/internal/store"
)

// hostForm is the dialog adding or editing a host.
type hostForm struct {
	open      bool
	host      store.Host // what is edited; ID "" for a new host
	label     string
	address   string
	port      string
	username  string
	auth      int // 0 password, 1 private key
	secret    string
	oldSecret string
	keyPath   string
	jump      string // the jump host's option, noJump for none
	err       string
	connect   bool // connect once saved
	// retry is the failed tab the form was opened from, which connecting
	// dials again rather than opening another tab.
	retry *tab
}

const noJump = "None (connect directly)"

func (a *app) newHost() {
	a.form = hostForm{open: true, port: "22", jump: noJump}
}

// jumpOptions lists the hosts that h may jump through, as the form's
// options, with their IDs: every other host whose own way there does not
// go through h. The first option, noJump, has ID "".
func (a *app) jumpOptions(h store.Host) (labels, ids []string) {
	labels, ids = []string{noJump}, []string{""}
	for _, j := range a.hosts {
		if j.ID == h.ID && h.ID != "" {
			continue
		}
		if h.ID != "" {
			if chain, err := store.Chain(a.hosts, j); err != nil ||
				slices.ContainsFunc(chain, func(x store.Host) bool { return x.ID == h.ID }) {
				continue
			}
		}
		label := j.Title()
		if t := j.Target(); t != label {
			label += " (" + t + ")"
		}
		for slices.Contains(labels, label) {
			label += " "
		}
		labels, ids = append(labels, label), append(ids, j.ID)
	}
	return labels, ids
}

func (a *app) editHost(h store.Host) {
	f := hostForm{
		open:     true,
		host:     h,
		label:    h.Label,
		address:  h.Address,
		port:     strconv.Itoa(h.Port),
		username: h.Username,
		keyPath:  h.KeyPath,
		jump:     noJump,
	}
	labels, ids := a.jumpOptions(h)
	if i := slices.Index(ids, h.JumpID); i > 0 {
		f.jump = labels[i]
	}
	if h.Auth == store.AuthKey {
		f.auth = 1
	}
	if a.store != nil {
		f.secret = a.store.Secret(h.ID)
		f.oldSecret = f.secret
	}
	a.form = f
}

// saveHost validates and saves the form, reporting whether it did.
func (a *app) saveHost() bool {
	f := &a.form
	h := f.host
	h.Label = strings.TrimSpace(f.label)
	h.Address = strings.TrimSpace(f.address)
	h.Username = strings.TrimSpace(f.username)
	// "user@host" typed into the address fills the username too.
	if u, rest, ok := strings.Cut(h.Address, "@"); ok && h.Username == "" {
		h.Username, h.Address = u, rest
	}
	if h.Address == "" {
		f.err = "Enter the host's address."
		return false
	}
	port, err := strconv.Atoi(strings.TrimSpace(f.port))
	if f.port == "" {
		port, err = 22, nil
	}
	if err != nil || port < 1 || port > 65535 {
		f.err = "The port is a number from 1 to 65535."
		return false
	}
	h.Port = port
	h.Auth, h.KeyPath = store.AuthPassword, ""
	if f.auth == 1 {
		h.Auth, h.KeyPath = store.AuthKey, strings.TrimSpace(f.keyPath)
		if h.KeyPath == "" {
			f.err = "Choose the private key file."
			return false
		}
	}
	labels, ids := a.jumpOptions(h)
	h.JumpID = ""
	if i := slices.Index(labels, f.jump); i > 0 {
		h.JumpID = ids[i]
	}
	if _, err := store.Chain(a.hosts, h); err != nil {
		f.err = err.Error()
		return false
	}
	if a.store == nil {
		f.err = "The database is not open."
		return false
	}
	saved, err := a.store.Save(context.Background(), h)
	if err != nil {
		f.err = err.Error()
		return false
	}
	if err := a.store.SetSecret(saved.ID, f.secret, f.oldSecret); err != nil {
		a.toast = "Could not save the password to the Keychain: " + err.Error()
	}
	a.reload()
	a.selected = saved.ID
	// Open tabs of the host take its new title.
	for _, t := range a.tabs {
		if t.host.ID == saved.ID {
			t.host = saved
		}
	}
	if f.connect {
		if i := slices.Index(a.tabs, f.retry); f.retry != nil && i >= 0 {
			a.active = i
			a.reconnect(f.retry)
		} else {
			a.connect(saved)
		}
	}
	return true
}

// chooseKey asks for a private key file, on a goroutine as the dialog
// waits for the user.
func (a *app) chooseKey() {
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:          a.win,
			Title:           "Choose a private key",
			DefaultPath:     homeSSH(),
			ShowHiddenFiles: true,
		})
		if err != nil || len(paths) == 0 {
			return
		}
		a.post(func() { a.form.keyPath = paths[0] })
	}()
}

func (a *app) hostFormView(c *ui.Context) {
	f := &a.form
	t := c.Theme()
	title := "New Host"
	if f.host.ID != "" {
		title = "Edit Host"
	}
	ui.Modal(c, &f.open, func() {
		ui.Column(c).Width(440).Gap(14).Children(func() {
			ui.Text(c, title).FontSize(17).Bold()
			ui.Form(c, func() {
				ui.Field(c, "Label", func() {
					ui.TextInput(c.Key("label"), &f.label).Placeholder("My server")
				})
				ui.Field(c, "Address", func() {
					ui.TextInput(c.Key("address"), &f.address).Placeholder("example.com or 10.0.0.2").AutoFocus()
				})
				ui.Field(c, "Port", func() {
					ui.TextInput(c.Key("port"), &f.port).Placeholder("22").Width(90)
				})
				ui.Field(c, "Username", func() {
					ui.TextInput(c.Key("username"), &f.username).Placeholder("root")
				})
				ui.Field(c, "Jump host", func() {
					labels, _ := a.jumpOptions(f.host)
					ui.Select(c.Key("jump"), &f.jump, labels)
				}).Description("Connect through this host first, as ssh -J.")
				ui.Field(c, "Auth", func() {
					ui.Segmented(c.Key("auth"), &f.auth, "Password", "Private key")
				})
				if f.auth == 0 {
					ui.Field(c, "Password", func() {
						ui.TextInput(c.Key("password"), &f.secret).Password()
					}).Description("Kept in the macOS Keychain.")
				} else {
					ui.Field(c, "Key file", func() {
						ui.Row(c).Gap(6).Children(func() {
							ui.TextInput(c.Key("keypath"), &f.keyPath).Placeholder("~/.ssh/id_ed25519").Grow(1)
							if ui.Button(c.Key("choose"), "Choose…").Clicked() {
								a.chooseKey()
							}
						})
					})
					ui.Field(c, "Passphrase", func() {
						ui.TextInput(c.Key("passphrase"), &f.secret).Password().Placeholder("if the key has one")
					}).Description("Kept in the macOS Keychain.")
				}
			})
			if f.err != "" {
				ui.Text(c, f.err).TextColor(t.Danger)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c.Key("cancel"), "Cancel").Clicked() {
					f.open = false
				}
				if ui.Button(c.Key("save"), "Save").Clicked() {
					f.connect = false
					if a.saveHost() {
						f.open = false
					}
				}
				if ui.PrimaryButton(c.Key("saveConnect"), "Save & Connect").Clicked() {
					f.connect = true
					if a.saveHost() {
						f.open = false
					}
				}
			})
		})
	})
}

// deleteDialog asks before deleting a host.
type deleteDialog struct {
	open bool
	host store.Host
}

func (a *app) deleteHostView(c *ui.Context) {
	d := &a.deleting
	if !d.open {
		return
	}
	switch ui.AlertDialog(c, &d.open, "Delete “"+d.host.Title()+"”?",
		"Its saved password goes too. Open sessions stay open.", "Cancel", "Delete") {
	case 1:
		if a.store != nil {
			if err := a.store.Delete(context.Background(), d.host.ID); err != nil {
				a.toast = err.Error()
			}
		}
		if a.selected == d.host.ID {
			a.selected = ""
		}
		a.reload()
	}
}
