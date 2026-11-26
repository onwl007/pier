package app

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pier/internal/sshx"
	"pier/internal/store"
)

const (
	formPassword = iota
	formKey
	formAgent
	formGroup
)

// hostForm is the dialog adding or editing a host.
type hostForm struct {
	proxyURL       string
	credential     string
	open           bool
	host           store.Host // what is edited; ID "" for a new host
	tags           string
	color          string
	label          string
	address        string
	port           string
	username       string
	auth           int
	secret         string
	oldSecret      string
	keyPath        string
	group          string
	jump           string // the jump host's option, noJump for none
	startupCommand string
	env            string
	notes          string
	forwardAgent   bool
	err            string
	connect        bool // connect once saved
	retry          *tab
}

var markerColors = map[string]ui.Color{
	"Red": ui.Hex("#FF453A"), "Orange": ui.Hex("#FF9F0A"), "Green": ui.Hex("#30D158"),
	"Blue": ui.Hex("#0A84FF"), "Purple": ui.Hex("#5E5CE6"),
}

const noJump = "None (connect directly)"

func (a *app) newHost() {
	m := a.msg(nil)
	a.form = hostForm{
		credential: m.CredHostLogin(),
		open:       true,
		color:      m.ColorNone(),
		port:       "22",
		jump:       m.HostFormNoJump(),
		group:      m.GroupsNoGroup(),
	}
	if len(a.groups) > 0 {
		a.form.jump = m.GroupsInheritJump()
		a.form.auth = formGroup
	}
}

func (a *app) jumpOptions(h store.Host) (labels, ids []string) {
	m := a.msg(nil)
	inherit := m.GroupsInheritJump()
	labels, ids = []string{m.HostFormNoJump()}, []string{""}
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
		for label == inherit || slices.Contains(labels, label) {
			label += " "
		}
		labels, ids = append(labels, label), append(ids, j.ID)
	}
	return labels, ids
}

func (a *app) editHost(h store.Host) {
	m := a.msg(nil)
	f := hostForm{
		credential:     m.CredHostLogin(),
		open:           true,
		host:           h,
		proxyURL:       h.ProxyURL,
		label:          h.Label,
		tags:           h.Tags,
		color:          colorLabel(m, cmp.Or(h.Color, "None")),
		address:        h.Address,
		port:           strconv.Itoa(h.Port),
		username:       h.Username,
		keyPath:        h.KeyPath,
		jump:           m.HostFormNoJump(),
		group:          a.groupLabel(h.GroupID),
		startupCommand: h.StartupCommand,
		env:            h.Env,
		notes:          h.Notes,
		forwardAgent:   h.ForwardAgent,
	}
	if len(a.groups) > 0 {
		f.jump = m.GroupsInheritJump()
	}
	labels, ids := a.jumpOptions(h)
	if i := slices.Index(ids, h.JumpID); i > 0 {
		f.jump = labels[i]
	}
	if h.JumpID == store.DirectJump {
		f.jump = m.HostFormNoJump()
	}
	if item, ok := a.credentialByID(h.CredentialID); ok {
		f.credential = a.credentialLabelFor(m, item)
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

func (a *app) saveHost() bool {
	m := a.msg(nil)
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
	h.Color = colorFromLabel(m, f.color)
	if h.Color == "None" {
		h.Color = ""
	}
	h.Label = strings.TrimSpace(f.label)
	h.Address = strings.TrimSpace(f.address)
	h.Username = strings.TrimSpace(f.username)
	h.StartupCommand = strings.TrimSpace(f.startupCommand)
	h.Env = strings.TrimSpace(f.env)
	h.Notes = strings.TrimSpace(f.notes)
	h.ForwardAgent = f.forwardAgent
	if u, rest, ok := strings.Cut(h.Address, "@"); ok && h.Username == "" {
		h.Username, h.Address = u, rest
	}
	if h.Address == "" {
		f.err = m.HostFormErrAddress()
		return false
	}
	port, err := strconv.Atoi(strings.TrimSpace(f.port))
	if f.port == "" {
		port, err = 22, nil
	}
	if err != nil || port < 1 || port > 65535 {
		f.err = m.HostFormErrPort()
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
			f.err = m.HostFormErrKeyPath()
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
	if (f.jump == noJump || f.jump == m.HostFormNoJump()) && h.GroupID != "" {
		h.JumpID = store.DirectJump
	}
	if _, _, err := a.groups.Route(a.hosts, h); err != nil {
		f.err = err.Error()
		return false
	}
	if a.store == nil {
		f.err = m.CommonDbNotOpen()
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

func (a *app) chooseKey() {
	title := a.msg(nil).HostFormChooseKeyTitle()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:          a.win,
			Title:           title,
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
	m := a.msg(c)
	title := m.HostFormNewTitle()
	if f.host.ID != "" {
		title = m.HostFormEditTitle()
	}
	ui.Modal(c, &f.open, func() {
		ui.Column(c).Width(modalWidth(c, 490)).Gap(12).Children(func() {
			sheetHeader(c, title, m.HostFormSubtitle())
			ui.Scroll(c).MaxHeight(475).Children(func() {
				ui.Column(c).Gap(10).Children(func() {
					insetCard(c, m.HostFormSecConnection(), func() {
						ui.Form(c, func() {
							ui.Field(c, m.HostFormLabel(), func() {
								ui.TextInput(c.Key("label"), &f.label).Placeholder(m.HostFormLabelPlaceholder())
							})
							ui.Field(c, m.HostFormAddress(), func() {
								ui.Row(c).Gap(6).Children(func() {
									ui.TextInput(c.Key("address"), &f.address).Label(m.HostFormAddress()).Placeholder(m.HostFormAddressPlaceholder()).AutoFocus().Grow(1)
									ui.TextInput(c.Key("port"), &f.port).Label(m.HostFormPort()).Placeholder("22").Width(72)
								})
							})
							ui.Field(c, m.HostFormUsername(), func() {
								ui.TextInput(c.Key("username"), &f.username).Placeholder("root")
							})
							if len(a.groups) > 0 {
								ui.Field(c, m.HostFormGroup(), func() { labels, _ := a.groupOptions(""); ui.Select(c.Key("group"), &f.group, labels) })
							}
							ui.Field(c, m.HostFormTagsColor(), func() {
								ui.Row(c).Gap(6).Children(func() {
									ui.TextInput(c.Key("tags"), &f.tags).Label(m.HostFormTags()).Placeholder(m.HostFormTagsPlaceholder()).Grow(1)
									ui.Select(c.Key("color"), &f.color, colorLabels(m)).Label(m.HostFormMarkerColor())
								})
							})
						})
					})
					insetCard(c, m.HostFormSecAuth(), func() {
						ui.Form(c, func() {
							useHostLogin := true
							if len(a.credentials) > 0 {
								opts, _ := a.credentialOptions(false)
								ui.Field(c, m.HostFormCredential(), func() { ui.Select(c, &f.credential, opts) })
								if f.credential != m.CredHostLogin() && f.credential != hostLogin {
									useHostLogin = false
								}
							}
							if useHostLogin {
								ui.Field(c, m.HostFormAuth(), func() {
									if len(a.groups) > 0 || f.auth == formGroup {
										ui.Segmented(c.Key("auth"), &f.auth, m.HostFormAuthPassword(), m.HostFormAuthKey(), m.HostFormAuthAgent(), m.HostFormAuthGroup())
									} else {
										ui.Segmented(c.Key("auth"), &f.auth, m.HostFormAuthPassword(), m.HostFormAuthKey(), m.HostFormAuthAgent())
									}
								})
								if f.auth == formPassword {
									ui.Field(c, m.HostFormPassword(), func() {
										ui.TextInput(c.Key("password"), &f.secret).Password()
									}).Description(m.HostFormKeychainDesc(a.keychainName(m)))
								} else if f.auth == formGroup {
									ui.Field(c, m.HostFormPassphrase(), func() {
										ui.TextInput(c.Key("groupsecret"), &f.secret).Password().Placeholder(m.HostFormGroupSecretPlaceholder())
									})
								} else if f.auth == formKey {
									ui.Field(c, m.HostFormKeyFile(), func() {
										ui.Row(c).Gap(6).Children(func() {
											ui.TextInput(c.Key("keypath"), &f.keyPath).Placeholder("~/.ssh/id_ed25519").Grow(1)
											if ui.Button(c.Key("choose"), m.CommonChooseEllipsis()).Clicked() {
												a.chooseKey()
											}
										})
									})
									ui.Field(c, m.HostFormPassphrase(), func() {
										ui.TextInput(c.Key("passphrase"), &f.secret).Password().Placeholder(m.HostFormPassphrasePlaceholder())
									}).Description(m.HostFormKeychainDesc(a.keychainName(m)))
								}
							}
						})
					})
					insetCard(c, m.HostFormSecRouting(), func() {
						ui.Form(c, func() {
							ui.Field(c, m.HostFormJumpHost(), func() {
								labels, _ := a.jumpOptions(f.host)
								if len(a.groups) > 0 {
									labels = append([]string{m.GroupsInheritJump()}, labels...)
								}
								ui.Select(c.Key("jump"), &f.jump, labels)
							}).Description(m.HostFormJumpDesc())
							ui.Field(c, m.HostFormFirstHopProxy(), func() {
								ui.TextInput(c.Key("proxy"), &f.proxyURL).Label(m.HostFormProxyURL()).Placeholder(m.HostFormProxyPlaceholder())
							})
						})
					})
					insetCard(c, m.HostFormSecExtras(), func() {
						ui.Form(c, func() {
							ui.Field(c, m.HostFormStartupCmd(), func() {
								ui.TextInput(c.Key("startupCmd"), &f.startupCommand).Label(m.HostFormStartupCmd()).Placeholder(m.HostFormStartupPlaceholder())
							})
							ui.Field(c, m.HostFormEnv(), func() {
								ui.TextArea(c.Key("hostEnv"), &f.env).Label(m.HostFormEnv()).Placeholder(m.HostFormEnvPlaceholder()).Lines(2, 4)
							})
							ui.Field(c, m.HostFormNotes(), func() {
								ui.TextArea(c.Key("hostNotes"), &f.notes).Label(m.HostFormNotes()).Placeholder(m.HostFormNotesPlaceholder()).Lines(2, 5)
							})
							ui.Checkbox(c.Key("forwardAgent"), &f.forwardAgent, m.HostFormForwardAgent()).Tooltip(m.HostFormForwardAgentDesc())
						})
					})
				})
			})
			if f.err != "" {
				ui.Text(c, f.err).FontSize(12).TextColor(t.Danger)
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c.Key("cancel"), m.CommonCancel()).Clicked() {
					f.open = false
				}
				if ui.Button(c.Key("save"), m.CommonSave()).Clicked() {
					f.connect = false
					if a.saveHost() {
						f.open = false
					}
				}
				if ui.PrimaryButton(c.Key("saveConnect"), m.HostFormSaveConnect()).Clicked() {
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
	m := a.msg(c)
	ui.Modal(c, &d.open, func() {
		ui.Column(c).Width(340).Gap(12).Children(func() {
			sheetHeader(c, m.DupTitle(), "")
			ui.TextInput(c, &d.name).Label(m.DupCopyName()).AutoFocus()
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				ui.Button(c, m.CommonCancel()).OnClick(func() { d.open = false })
				ui.PrimaryButton(c, m.CommonDuplicate()).Disabled(strings.TrimSpace(d.name) == "").OnClick(func() {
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
	m := a.msg(c)
	if d.choosing {
		ui.Modal(c, &d.choosing, func() {
			ui.Column(c).Width(360).Gap(12).Children(func() {
				sheetHeader(c, m.DelSelectTitle(), "")
				ui.Scroll(c).Height(230).Children(func() {
					ui.Column(c).Gap(4).Children(func() {
						for i := range d.choices {
							h := &d.choices[i]
							ui.Checkbox(c.Key(h.id), &h.selected, h.name)
						}
					})
				})
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(func() { d.choosing = false })
					ui.PrimaryButton(c, m.CommonContinue()).Disabled(!slices.ContainsFunc(d.choices, func(h hostChoice) bool { return h.selected })).OnClick(func() {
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
	title, message := m.DelHostTitle(d.host.Title()), m.DelHostMsg()
	ids := d.ids
	if len(ids) > 0 {
		title = m.DelMultiTitle(len(ids))
		message = m.DelMultiMsg()
	} else {
		ids = []string{d.host.ID}
	}
	switch ui.AlertDialog(c, &d.open, title, message, m.CommonCancel(), m.CommonDelete()) {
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
