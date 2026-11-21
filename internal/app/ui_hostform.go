package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"mygoterm/internal/sshx"
	"mygoterm/internal/store"
)

const (
	formPassword = iota
	formKey
	formAgent
	formGroup
)

// hostForm is the dialog adding or editing a host.
type hostForm struct {
	proxyURL   string
	credential string
	open       bool
	host       store.Host // what is edited; ID "" for a new host
	tags       string
	color      string
	label      string
	address    string
	port       string
	username   string
	auth       int
	secret     string
	oldSecret  string
	keyPath    string
	group      string
	jump       string // the jump host's option, noJump for none
	err        string
	connect    bool // connect once saved
	// retry is the failed tab the form was opened from, which connecting
	// dials again rather than opening another tab.
	retry *tab
}

var markerOptions = []string{"None", "Red", "Orange", "Green", "Blue", "Purple"}
var markerColors = map[string]ui.Color{
	"Red": ui.Hex("#FF453A"), "Orange": ui.Hex("#FF9F0A"), "Green": ui.Hex("#30D158"),
	"Blue": ui.Hex("#0A84FF"), "Purple": ui.Hex("#5E5CE6"),
}

const noJump = "None (connect directly)"

func (a *app) newHost() {
	a.form = hostForm{credential: hostLogin, open: true, color: "None", port: "22", jump: noJump, group: noGroup}
	if len(a.groups) > 0 {
		a.form.jump = inheritJump
		a.form.auth = formGroup
	}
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
			if _, chain, err := a.groups.Route(a.hosts, j); err != nil ||
				slices.ContainsFunc(chain, func(x store.Host) bool { return x.ID == h.ID }) {
				continue
			}
		}
		label := j.Title()
		if t := j.Target(); t != label {
			label += " (" + t + ")"
		}
		for label == inheritJump || slices.Contains(labels, label) {
			label += " "
		}
		labels, ids = append(labels, label), append(ids, j.ID)
	}
	return labels, ids
}

func (a *app) editHost(h store.Host) {
	f := hostForm{credential: hostLogin,
		open:     true,
		host:     h,
		proxyURL: h.ProxyURL, label: h.Label, tags: h.Tags, color: cmp.Or(h.Color, "None"),
		address:  h.Address,
		port:     strconv.Itoa(h.Port),
		username: h.Username,
		keyPath:  h.KeyPath,
		jump:     noJump,
		group:    a.groupLabel(h.GroupID),
	}
	if len(a.groups) > 0 {
		f.jump = inheritJump
	}
	labels, ids := a.jumpOptions(h)
	if i := slices.Index(ids, h.JumpID); i > 0 {
		f.jump = labels[i]
	}
	if h.JumpID == store.DirectJump {
		f.jump = noJump
	}
	if item, ok := a.credentialByID(h.CredentialID); ok {
		f.credential = credentialLabel(item)
	}
	if h.Auth == store.AuthAgent {
		f.auth = formAgent
	}
	if h.Auth == store.AuthGroup {
		f.auth = formGroup
	}
	if h.Auth == store.AuthKey {
		f.auth = formKey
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
	var tags []string
	seen := make(map[string]bool)
	for tag := range strings.SplitSeq(f.tags, ",") {
		tag = strings.TrimSpace(tag)
		key := strings.ToLower(tag)
		if tag != "" && !seen[key] {
			tags = append(tags, tag)
			seen[key] = true
		}
	}
	h.Tags = strings.Join(tags, ", ")
	h.ProxyURL = strings.TrimSpace(f.proxyURL)
	if h.ProxyURL != "" {
		if _, err := sshx.ParseProxy(h.ProxyURL); err != nil {
			f.err = err.Error()
			return false
		}
	}
	h.Color = f.color
	if h.Color == "None" {
		h.Color = ""
	}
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
	_, credIDs := a.credentialOptions(false)
	h.CredentialID = credIDs[f.credential]
	if h.CredentialID != "" {
		h.Auth = store.AuthCredential
	} else if f.auth == formAgent {
		h.Auth = store.AuthAgent
	} else if f.auth == formKey {
		h.Auth, h.KeyPath = store.AuthKey, strings.TrimSpace(f.keyPath)
		if h.KeyPath == "" {
			f.err = "Choose the private key file."
			return false
		}
	}
	if h.CredentialID == "" && f.auth == formGroup {
		h.Auth = store.AuthGroup
	}
	_, groups := a.groupOptions("")
	h.GroupID = groups[f.group]
	labels, ids := a.jumpOptions(h)
	h.JumpID = ""
	if i := slices.Index(labels, f.jump); i > 0 {
		h.JumpID = ids[i]
	}
	if f.jump == noJump && h.GroupID != "" {
		h.JumpID = store.DirectJump
	}
	if _, _, err := a.groups.Route(a.hosts, h); err != nil {
		f.err = err.Error()
		return false
	}
	if a.store == nil {
		f.err = "The database is not open."
		return false
	}
	secret := f.secret
	if h.CredentialID != "" || h.Auth == store.AuthAgent {
		secret = ""
	}
	var replacement *string
	removingHostLogin := f.host.ID != "" && f.host.Auth != h.Auth && (h.Auth == store.AuthAgent || h.Auth == store.AuthCredential)
	if secret != f.oldSecret || removingHostLogin {
		replacement = &secret
	}
	saved, err := a.store.SaveHostWithSecret(context.Background(), h, replacement)
	if errors.Is(err, store.ErrCredentialCleanup) {
		a.toast = err.Error()
	} else if err != nil {
		f.err = err.Error()
		return false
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
		ui.Column(c).Width(490).Gap(12).Children(func() {
			sheetHeader(c, title, "Configure host endpoint, authentication and jump routing.")
			ui.Scroll(c).MaxHeight(475).Children(func() {
				ui.Column(c).Gap(10).Children(func() {
					insetCard(c, "CONNECTION", func() {
						ui.Form(c, func() {
							ui.Field(c, "Label", func() {
								ui.TextInput(c.Key("label"), &f.label).Placeholder("My server")
							})
							ui.Field(c, "Address", func() {
								ui.Row(c).Gap(6).Children(func() {
									ui.TextInput(c.Key("address"), &f.address).Label("Address").Placeholder("example.com or 10.0.0.2").AutoFocus().Grow(1)
									ui.TextInput(c.Key("port"), &f.port).Label("Port").Placeholder("22").Width(72)
								})
							})
							ui.Field(c, "Username", func() {
								ui.TextInput(c.Key("username"), &f.username).Placeholder("root")
							})
							if len(a.groups) > 0 {
								ui.Field(c, "Group", func() { labels, _ := a.groupOptions(""); ui.Select(c.Key("group"), &f.group, labels) })
							}
							ui.Field(c, "Tags / color", func() {
								ui.Row(c).Gap(6).Children(func() {
									ui.TextInput(c.Key("tags"), &f.tags).Label("Tags").Placeholder("Tags, comma-separated").Grow(1)
									ui.Select(c.Key("color"), &f.color, markerOptions).Label("Marker color")
								})
							})
						})
					})
					insetCard(c, "AUTHENTICATION", func() {
						ui.Form(c, func() {
							if len(a.credentials) > 0 {
								opts, _ := a.credentialOptions(false)
								ui.Field(c, "Credential", func() { ui.Select(c, &f.credential, opts) })
								if f.credential != hostLogin {
									return
								}
							}
							ui.Field(c, "Auth", func() {
								if len(a.groups) > 0 || f.auth == formGroup {
									ui.Segmented(c.Key("auth"), &f.auth, "Password", "Private key", "SSH Agent", "Group default")
								} else {
									ui.Segmented(c.Key("auth"), &f.auth, "Password", "Private key", "SSH Agent")
								}
							})
							if f.auth == formPassword {
								ui.Field(c, "Password", func() {
									ui.TextInput(c.Key("password"), &f.secret).Password()
								}).Description("Kept in the " + keychainName() + ".")
							} else if f.auth == formGroup {
								ui.Field(c, "Passphrase", func() {
									ui.TextInput(c.Key("groupsecret"), &f.secret).Password().Placeholder("If the inherited key is encrypted")
								})
							} else if f.auth == formKey {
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
								}).Description("Kept in the " + keychainName() + ".")
							}
						})
					})
					insetCard(c, "ROUTING & PROXY", func() {
						ui.Form(c, func() {
							ui.Field(c, "Jump host", func() {
								labels, _ := a.jumpOptions(f.host)
								if len(a.groups) > 0 {
									labels = append([]string{inheritJump}, labels...)
								}
								ui.Select(c.Key("jump"), &f.jump, labels)
							}).Description("Connect through this host first, as ssh -J.")
							ui.Field(c, "First-hop proxy", func() {
								ui.TextInput(c.Key("proxy"), &f.proxyURL).Label("Proxy URL").Placeholder("socks5://host:port or http://host:port")
							})
						})
					})
				})
			})
			if f.err != "" {
				ui.Text(c, f.err).FontSize(12).TextColor(t.Danger)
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

type duplicateDialog struct {
	open           bool
	sourceID, name string
}

func (a *app) duplicateHostView(c *ui.Context) {
	d := &a.duplicating
	ui.Modal(c, &d.open, func() {
		ui.Column(c).Width(320).Gap(12).Children(func() {
			ui.Text(c, "Duplicate host").Bold()
			ui.TextInput(c, &d.name).Label("Copy name").AutoFocus()
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				ui.Button(c, "Cancel").OnClick(func() { d.open = false })
				ui.PrimaryButton(c, "Duplicate").Disabled(strings.TrimSpace(d.name) == "").OnClick(func() {
					d.open = false
					source, name := d.sourceID, d.name
					go func() {
						id, err := a.store.DuplicateHost(context.Background(), source, name)
						a.post(func() {
							if err != nil {
								a.toast = err.Error()
								return
							}
							a.reload()
							a.selected = id
						})
					}()
				})
			})
		})
	})
}

type hostChoice struct {
	id, name string
	selected bool
}

type deleteDialog struct {
	open, choosing bool
	host           store.Host
	choices        []hostChoice
	ids            []string
}

func (a *app) selectHostsForDeletion(first string) {
	d := deleteDialog{choosing: true}
	for _, h := range a.filteredHosts() {
		d.choices = append(d.choices, hostChoice{id: h.ID, name: h.Title(), selected: h.ID == first})
	}
	a.deleting = d
}

func (a *app) deleteHostView(c *ui.Context) {
	d := &a.deleting
	if d.choosing {
		ui.Modal(c, &d.choosing, func() {
			ui.Column(c).Width(360).Gap(12).Children(func() {
				ui.Text(c, "Select hosts to delete").Bold()
				ui.Scroll(c).Height(230).Children(func() {
					ui.Column(c).Gap(4).Children(func() {
						for i := range d.choices {
							h := &d.choices[i]
							ui.Checkbox(c.Key(h.id), &h.selected, h.name)
						}
					})
				})
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, "Cancel").OnClick(func() { d.choosing = false })
					ui.PrimaryButton(c, "Continue").Disabled(!slices.ContainsFunc(d.choices, func(h hostChoice) bool { return h.selected })).OnClick(func() {
						d.ids = nil
						for _, h := range d.choices {
							if h.selected {
								d.ids = append(d.ids, h.id)
							}
						}
						d.choosing, d.open = false, true
					})
				})
			})
		})
		return
	}
	if !d.open {
		return
	}
	title, message := "Delete “"+d.host.Title()+"”?", "Its saved password goes too. Open sessions stay open."
	ids := d.ids
	if len(ids) > 0 {
		title = fmt.Sprintf("Delete %d selected hosts?", len(ids))
		message = "Their saved passwords go too. Open sessions stay open."
	} else {
		ids = []string{d.host.ID}
	}
	switch ui.AlertDialog(c, &d.open, title, message, "Cancel", "Delete") {
	case 1:
		if a.store != nil {
			if err := a.store.DeleteHosts(context.Background(), ids); err != nil {
				a.toast = err.Error()
			}
		}
		a.reload()
		if _, ok := a.hostByID(a.selected); !ok {
			a.selected = ""
		}
	}
}
