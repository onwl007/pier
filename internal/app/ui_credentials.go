package app

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"pier/internal/sshx"
	"pier/internal/store"
	"pier/locales"
)

const hostLogin = "Host authentication"
const passwordLogin = "Password"

var keyAlgoLabels = []string{"Ed25519", "RSA 4096", "RSA 2048", "ECDSA P-256", "ECDSA P-384"}

func keyAlgoFromLabel(label string) string {
	switch label {
	case "RSA 4096":
		return store.KeyAlgoRSA4096
	case "RSA 2048":
		return store.KeyAlgoRSA2048
	case "ECDSA P-256":
		return store.KeyAlgoECDSAP256
	case "ECDSA P-384":
		return store.KeyAlgoECDSAP384
	default:
		return store.KeyAlgoEd25519
	}
}

func publicKeyAlgorithmLabel(pub string) string {
	kind, _, _ := strings.Cut(strings.TrimSpace(pub), " ")
	switch kind {
	case "ssh-ed25519":
		return "Ed25519"
	case "ssh-rsa":
		return "RSA"
	case "ecdsa-sha2-nistp256":
		return "ECDSA P-256"
	case "ecdsa-sha2-nistp384":
		return "ECDSA P-384"
	case "ecdsa-sha2-nistp521":
		return "ECDSA P-521"
	default:
		return ""
	}
}

type installChoice struct {
	label string
	tab   *tab
	sess  *sshx.Session
	host  store.Host
}

type credentialDialog struct {
	open, editing, deleting, working, generate bool
	installing, exporting                      bool
	sourceMode                                 int // 0 = file, 1 = paste PEM
	keyAlgo                                    string
	pemText                                    string
	exportPath                                 string
	revealPassword                             bool
	revealedLoaded                             bool

	installTarget     string
	installUseForHost bool
	installPassword   string

	draft                  store.Credential
	key, path, secret, err string
}

func (a *app) credentialLabelFor(m locales.Messages, c store.Credential) string {
	if c.IsKey {
		return m.CredKeyLabel(c.Name)
	}
	return m.CredIdentityLabel(c.Name)
}

func (a *app) credentialOptions(keysOnly bool) ([]string, map[string]string) {
	m := a.msg(nil)
	first := m.CredHostLogin()
	if keysOnly {
		first = m.CredPasswordLogin()
	}
	labels := []string{first}
	ids := map[string]string{first: ""}
	for _, item := range a.credentials {
		if keysOnly && !item.IsKey {
			continue
		}
		label := a.credentialLabelFor(m, item)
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
		a.toast = a.msg(nil).CommonDbNotOpen()
		return
	}
	a.library = &credentialDialog{open: true}
	if err := a.store.RetryCredentialCleanup(context.Background()); err != nil {
		a.library.err = err.Error()
	}
}

func (a *app) editCredential(item store.Credential, generate bool) {
	m := a.msg(nil)
	key := m.CredPasswordLogin()
	if k, ok := a.credentialByID(item.KeyID); ok {
		key = a.credentialLabelFor(m, k)
	}
	a.library = &credentialDialog{
		open:     true,
		editing:  true,
		draft:    item,
		key:      key,
		generate: generate,
		keyAlgo:  keyAlgoLabels[0],
	}
}

func sanitizeKeyFilename(name string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "id_pier"
	}
	return "id_" + strings.ToLower(b.String())
}

func (a *app) openExportKey(item store.Credential) {
	defaultPath := sanitizeKeyFilename(item.Name)
	if sshDir := homeSSH(); sshDir != "" {
		defaultPath = filepath.Join(sshDir, defaultPath)
	}
	a.library = &credentialDialog{
		open:       true,
		exporting:  true,
		draft:      item,
		exportPath: defaultPath,
	}
}

func (a *app) chooseExportKeyFile(d *credentialDialog) {
	title := a.msg(nil).CredExportDialogTitle()
	defaultPath := d.exportPath
	win := a.win
	go func() {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, Title: title, DefaultPath: defaultPath})
		a.post(func() {
			if a.library != d || !d.open || !d.exporting {
				return
			}
			if err != nil {
				d.err = err.Error()
			} else if path != "" {
				d.exportPath = path
				d.err = ""
			}
		})
	}()
}

func (a *app) runExportKeyFile(d *credentialDialog, closeOrList func()) {
	if d.working {
		return
	}
	m := a.msg(nil)
	exportPath := expandTilde(strings.TrimSpace(d.exportPath))
	if exportPath == "" {
		d.err = m.CredErrExportPath()
		return
	}
	id := d.draft.ID
	d.working = true
	d.err = ""
	go func() {
		sec, _, err := a.store.CredentialSecret(context.Background(), id)
		if err == nil {
			err = store.ExportPrivateKeyFile(exportPath, sec)
			clear(sec)
		}
		savedMsg := a.msg(nil).CredExportSavedToast(exportPath)
		a.post(func() {
			if a.library != d || !d.open {
				if err != nil {
					a.toast = err.Error()
				}
				return
			}
			d.working = false
			if err != nil {
				d.err = err.Error()
				return
			}
			closeOrList()
			a.toast = savedMsg
		})
	}()
}

func (a *app) copyPrivateKeyPEM(services ui.Services, d *credentialDialog, closeOrList func()) {
	if a.store == nil {
		return
	}
	sec, _, err := a.store.CredentialSecret(context.Background(), d.draft.ID)
	if err != nil {
		d.err = err.Error()
		return
	}
	defer clear(sec)
	services.WriteClipboard(string(sec))
	closeOrList()
	a.toast = a.msg(nil).CredPrivateKeyCopiedToast()
}

func (a *app) copyCredentialPassword(services ui.Services, item store.Credential) {
	if a.store == nil {
		a.toast = a.msg(nil).CommonDbNotOpen()
		return
	}
	sec, _, err := a.store.CredentialSecret(context.Background(), item.ID)
	if err != nil {
		a.toast = err.Error()
		return
	}
	defer clear(sec)
	services.WriteClipboard(string(sec))
	a.toast = a.msg(nil).CredPasswordCopiedToast()
}

func (a *app) toggleRevealPassword(d *credentialDialog) {
	if d.revealPassword {
		d.revealPassword = false
		return
	}
	if !d.revealedLoaded && d.secret == "" && d.draft.ID != "" && d.draft.KeyID == "" && a.store != nil {
		sec, _, err := a.store.CredentialSecret(context.Background(), d.draft.ID)
		if err != nil {
			d.err = err.Error()
			return
		}
		d.secret = string(sec)
		clear(sec)
		d.revealedLoaded = true
	}
	d.revealPassword = true
}

func (a *app) installChoices(m locales.Messages) ([]string, []installChoice) {
	var labels []string
	var choices []installChoice
	addTab := func(tb *tab) {
		if tb == nil || tb.local || tb.sess == nil || tb.state != tabConnected {
			return
		}
		if slices.ContainsFunc(choices, func(ch installChoice) bool { return ch.tab == tb }) {
			return
		}
		lbl := m.CredInstallTabOption(tb.label(m.SidebarLocalShell()))
		for slices.Contains(labels, lbl) {
			lbl += " "
		}
		labels = append(labels, lbl)
		choices = append(choices, installChoice{label: lbl, tab: tb, sess: tb.sess, host: tb.host})
	}
	if a.active >= 0 && a.active < len(a.tabs) {
		addTab(a.tabs[a.active])
	}
	for _, tb := range a.tabs {
		addTab(tb)
	}
	for _, h := range a.hosts {
		eff := a.effectiveHost(h)
		lbl := m.CredInstallHostOption(h.Title(), eff.Target())
		for slices.Contains(labels, lbl) {
			lbl += " "
		}
		labels = append(labels, lbl)
		choices = append(choices, installChoice{label: lbl, host: h})
	}
	return labels, choices
}

func (a *app) openInstallKey(item store.Credential) {
	m := a.msg(nil)
	labels, choices := a.installChoices(m)
	if len(choices) == 0 {
		if a.library != nil && a.library.open {
			a.library.err = m.CredInstallNoTargets()
		} else {
			a.toast = m.CredInstallNoTargets()
		}
		return
	}
	first := choices[0]
	a.library = &credentialDialog{
		open:              true,
		installing:        true,
		draft:             item,
		installTarget:     labels[0],
		installUseForHost: first.host.ID != "" && first.host.CredentialID != item.ID,
	}
}

func (a *app) buildInstallTarget(h store.Host, overridePassword string) (sshx.Target, error) {
	effective, chain, err := a.groups.Route(a.hosts, h)
	if err != nil {
		return sshx.Target{}, err
	}
	target := a.targetWithOrigin(h, effective)
	if overridePassword != "" {
		target.Password = overridePassword
	}
	for _, j := range chain {
		origJump := j
		if orig, ok := a.hostByID(j.ID); ok {
			origJump = orig
		}
		target.Jumps = append(target.Jumps, a.targetWithOrigin(origJump, j))
	}
	return target, nil
}

func (a *app) runInstallKey(d *credentialDialog, choice installChoice, closeOrList func()) {
	if d.working {
		return
	}
	m := a.msg(nil)
	if choice.tab != nil && (choice.tab.sess != choice.sess || choice.tab.state != tabConnected) {
		d.err = m.CredInstallEnded()
		return
	}
	keyItem := d.draft
	useForHost := d.installUseForHost && choice.host.ID != ""
	overridePW := d.installPassword
	hostRecord := choice.host
	var dialTarget sshx.Target
	if choice.tab == nil {
		var err error
		dialTarget, err = a.buildInstallTarget(hostRecord, overridePW)
		if err != nil {
			d.err = err.Error()
			return
		}
	}
	d.working = true
	d.err = ""
	d.installPassword = ""
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var err error
		if choice.tab != nil {
			err = choice.sess.InstallPublicKey(ctx, keyItem.PublicKey)
		} else {
			_, err = sshx.InstallPublicKeyToTarget(ctx, dialTarget, keyItem.PublicKey)
		}
		if err == nil && useForHost && a.store != nil {
			updated := hostRecord
			updated.Auth = store.AuthCredential
			updated.CredentialID = keyItem.ID
			updated.KeyPath = ""
			empty := ""
			_, saveErr := a.store.SaveHostWithSecret(ctx, updated, &empty)
			if saveErr != nil && !errors.Is(saveErr, store.ErrCredentialCleanup) {
				err = saveErr
			}
		}
		hostTitle := hostRecord.Title()
		a.post(func() {
			a.reload()
			if a.library != d || !d.open {
				if err != nil {
					a.toast = err.Error()
				}
				return
			}
			d.working = false
			if err != nil {
				d.err = err.Error()
				return
			}
			closeOrList()
			if hostTitle != "" {
				a.toast = a.msg(nil).CredInstalledOnHostToast(hostTitle)
			} else {
				a.toast = a.msg(nil).CredInstalledToast()
			}
		})
	}()
}

func expandTilde(p string) string {
	if tail, ok := strings.CutPrefix(p, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, tail)
		}
	}
	return p
}

func (a *app) chooseLibraryFile(d *credentialDialog) {
	title := a.msg(nil).CredChooseKeyTitle()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.win, Title: title, DefaultPath: homeSSH(), ShowHiddenFiles: true})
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

func (a *app) chooseCertificateFile(d *credentialDialog) {
	title := a.msg(nil).CredChooseCertTitle()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:          a.win,
			Title:           title,
			DefaultPath:     homeSSH(),
			ShowHiddenFiles: true,
			Filters:         []mygo.FileFilter{{Name: "OpenSSH Certificate", Extensions: []string{"pub"}}},
		})
		if err == nil && len(paths) > 0 {
			data, readErr := os.ReadFile(paths[0])
			a.post(func() {
				if a.library != d || !d.open {
					return
				}
				if readErr != nil {
					d.err = readErr.Error()
				} else {
					d.draft.Certificate = strings.TrimSpace(string(data))
					d.err = ""
				}
			})
			return
		}
		if err != nil {
			a.post(func() {
				if a.library == d && d.open {
					d.err = err.Error()
				}
			})
		}
	}()
}

func (a *app) saveCredential(d *credentialDialog) {
	if d.working {
		return
	}
	m := a.msg(nil)
	draft := d.draft
	_, keys := a.credentialOptions(true)
	draft.KeyID = keys[d.key]
	path := strings.TrimSpace(d.path)
	pemText := strings.TrimSpace(d.pemText)
	sourceMode := d.sourceMode
	secret := d.secret
	generate := d.generate
	algo := keyAlgoFromLabel(d.keyAlgo)
	errChooseKey := m.CredErrChooseKey()
	errPasteKey := m.CredErrPasteKey()
	d.working = true
	d.err = ""
	go func() {
		var material []byte
		var err error
		switch {
		case !draft.IsKey:
			if draft.KeyID == "" && secret != "" {
				material = []byte(secret)
			}
		case generate:
			material, draft.PublicKey, err = store.GenerateKeyWithAlgorithm(algo)
		case sourceMode == 1:
			if pemText != "" {
				material, draft.PublicKey, err = store.PreparePrivateKey([]byte(pemText), secret)
			} else if draft.ID == "" {
				err = errors.New(errPasteKey)
			}
		case path != "":
			resolved := expandTilde(path)
			var input []byte
			input, err = os.ReadFile(resolved)
			if err == nil {
				material, draft.PublicKey, err = store.PreparePrivateKey(input, secret)
			}
		case draft.ID == "":
			err = errors.New(errChooseKey)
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
	m := a.msg(c)
	services := c.Services()
	closeOrList := func() {
		if a.active < 0 && a.vaultSection == "keychain" {
			a.library = &credentialDialog{}
			return
		}
		a.openCredentials()
	}
	ui.Modal(c, &d.open, func() {
		ui.Column(c.Key("credentialsModal")).Width(modalWidth(c, 500)).Gap(14).Transition(modalSheetTransition(c)).Children(func() {
			sheetHeader(c, m.CredTitle(), m.CredSubtitle(a.keychainName(m)))
			if d.err != "" {
				ui.Text(c, d.err).FontSize(12).TextColor(t.Danger)
			}
			switch {
			case d.working:
				ui.Row(c).Padding(16).Center().Children(func() { ui.Spinner(c) })
			case d.exporting:
				insetCard(c, m.CredSecExport(), func() {
					ui.Text(c, m.CredExportSub()).FontSize(12).TextColor(t.TextMuted)
					ui.Field(c, m.CredExportPath(), func() {
						ui.Row(c).Gap(6).Children(func() {
							ui.TextInput(c.Key("exportKeyPath"), &d.exportPath).Grow(1)
							ui.Button(c.Key("chooseExportPath"), m.CommonChooseEllipsis()).OnClick(func() { a.chooseExportKeyFile(d) })
						})
					})
				})
				ui.Row(c).Gap(8).Wrap().Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(closeOrList)
					ui.Button(c.Key("copyPemBtn"), m.CredExportCopyBtn()).OnClick(func() { a.copyPrivateKeyPEM(services, d, closeOrList) })
					ui.PrimaryButton(c.Key("saveKeyFileBtn"), m.CredExportSaveBtn()).OnClick(func() { a.runExportKeyFile(d, closeOrList) })
				})
			case d.installing:
				labels, choices := a.installChoices(m)
				if len(choices) == 0 {
					ui.Text(c, m.CredInstallNoTargets()).FontSize(12.5).TextColor(t.TextMuted)
					ui.Row(c).Justify(ui.End).Children(func() {
						ui.PrimaryButton(c, m.CommonDone()).OnClick(closeOrList)
					})
					return
				}
				idx := slices.Index(labels, d.installTarget)
				if idx < 0 {
					idx = 0
					d.installTarget = labels[0]
				}
				selected := choices[idx]
				eff := a.effectiveHost(selected.host)
				account := cmp.Or(eff.Username, "root")
				addr := selected.host.Address
				if selected.tab != nil && selected.sess != nil {
					account = selected.sess.Account()
				}
				insetCard(c, m.CredSecInstall(), func() {
					ui.Form(c, func() {
						ui.Field(c, m.CredInstallTarget(), func() {
							ui.Select(c.Key("installTarget"), &d.installTarget, labels).OnChange(func() {
								d.err = ""
								if i := slices.Index(labels, d.installTarget); i >= 0 {
									d.installUseForHost = choices[i].host.ID != "" && choices[i].host.CredentialID != d.draft.ID
								}
							})
						})
						if selected.tab == nil {
							ui.Field(c, m.HostFormPassword(), func() {
								ui.TextInput(c.Key("installPw"), &d.installPassword).Password().Placeholder(m.CredInstallPasswordPrompt(eff.Target()))
							})
						}
					})
					ui.Text(c, m.CredInstallConfirm(d.draft.Name, account, addr)).FontSize(12.5).FontWeight(600)
					ui.Text(c, m.CredInstallNote()).FontSize(11.5).TextColor(t.TextMuted)
					if selected.host.ID != "" {
						ui.Checkbox(c.Key("installUseKey"), &d.installUseForHost, m.CredInstallUseForHost(d.draft.Name))
					}
				})
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(closeOrList)
					ui.PrimaryButton(c.Key("confirmInstallKey"), m.CredInstallAction()).OnClick(func() {
						a.runInstallKey(d, selected, closeOrList)
					})
				})
			case d.deleting:
				ui.Text(c, m.CredDeleteConfirm(d.draft.Name)).FontSize(14).FontWeight(500)
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(closeOrList)
					ui.Button(c, m.CredDeleteBtn()).OnClick(func() {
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
				ui.Scroll(c).MaxHeight(420).Children(func() {
					insetCard(c, m.CredSecDetails(), func() {
						ui.Form(c, func() {
							ui.Field(c, m.CredName(), func() { ui.TextInput(c.Key("credName"), &d.draft.Name).AutoFocus() })
							if d.draft.IsKey {
								if d.generate {
									ui.Field(c, m.CredKeyType(), func() {
										ui.Select(c.Key("keyAlgo"), &d.keyAlgo, keyAlgoLabels)
									})
								} else {
									ui.Field(c, m.CredSourceLabel(), func() {
										ui.Segmented(c.Key("keySource"), &d.sourceMode, m.CredSourceFile(), m.CredSourcePaste())
									})
									if d.sourceMode == 0 {
										ui.Field(c, m.CredKeyFile(), func() {
											ui.Row(c).Gap(4).Children(func() {
												ui.TextInput(c.Key("keyFilePath"), &d.path).Placeholder("~/.ssh/id_ed25519").Grow(1)
												ui.Button(c.Key("chooseKeyFile"), m.CommonChooseEllipsis()).OnClick(func() { a.chooseLibraryFile(d) })
											})
										})
									} else {
										ui.Field(c, m.CredKeyPEM(), func() {
											ui.TextArea(c.Key("keyPemText"), &d.pemText).Placeholder(m.CredKeyPEMPlaceholder()).Lines(4, 7)
										})
									}
									ui.Field(c, m.CredFilePassphrase(), func() {
										ui.TextInput(c.Key("keyPassphrase"), &d.secret).Password()
									})
									ui.Field(c, m.CredCertificate(), func() {
										ui.Column(c).Gap(6).Children(func() {
											ui.TextArea(c.Key("keyCertText"), &d.draft.Certificate).Placeholder(m.CredCertPlaceholder()).Lines(2, 3)
											ui.Row(c).Gap(6).Children(func() {
												ui.Button(c.Key("chooseCertFile"), m.CredChooseCertBtn()).OnClick(func() { a.chooseCertificateFile(d) })
												if strings.TrimSpace(d.draft.Certificate) != "" {
													ui.Button(c.Key("clearCert"), m.CredClearCertBtn()).OnClick(func() { d.draft.Certificate = "" })
												}
											})
										})
									})
								}
							} else {
								ui.Field(c, m.CredUsername(), func() { ui.TextInput(c.Key("idUser"), &d.draft.Username) })
								opts, _ := a.credentialOptions(true)
								ui.Field(c, m.CredAuthentication(), func() { ui.Select(c.Key("idAuth"), &d.key, opts) })
								if d.key == m.CredPasswordLogin() || d.key == passwordLogin {
									ui.Field(c, m.CredPassword(), func() {
										ui.Row(c).Gap(6).Children(func() {
											field := ui.TextInput(c.Key("idPassword"), &d.secret).Grow(1)
											if !d.revealPassword {
												field.Password()
											}
											if d.draft.ID != "" && d.draft.KeyID == "" {
												field.Placeholder(m.CredKeepPasswordPlaceholder())
											}
											if d.draft.ID != "" && d.draft.KeyID == "" || d.secret != "" {
												toggleLabel := m.CredShowPassword()
												if d.revealPassword {
													toggleLabel = m.CredHidePassword()
												}
												ui.Button(c.Key("revealPw"), toggleLabel).OnClick(func() { a.toggleRevealPassword(d) })
											}
										})
									})
								}
							}
						})
					})
				})
				ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
					ui.Button(c, m.CommonCancel()).OnClick(closeOrList)
					ui.PrimaryButton(c, m.CredSaveBtn()).OnClick(func() { a.saveCredential(d) })
				})
			default:
				ui.Scroll(c).MaxHeight(320).Children(func() {
					ui.Column(c).Gap(6).Children(func() {
						for _, item := range a.credentials {
							ui.Row(c.Key(item.ID)).Padding(8, 10).Gap(6).Radius(8).Background(p.elevated).Border(1, p.border).AlignItems(ui.Center).Children(func() {
								glyph(c, "key", iconKey, 14, t.Accent)
								ui.Text(c, a.credentialLabelFor(m, item)).FontSize(13).FontWeight(500).Grow(1).SingleLine()
								if item.IsKey && item.Certificate != "" {
									pill(c, m.CredCertBadge(), t.Accent.Alpha(0.16), t.Accent)
								}
								if item.IsKey {
									ui.Button(c.Key("mInst-"+item.ID), m.CredInstallEllipsis()).OnClick(func() { a.openInstallKey(item) })
									ui.Button(c.Key("mCopyPub-"+item.ID), m.CredCopyPubKey()).OnClick(func() {
										services.WriteClipboard(item.PublicKey)
										a.toast = m.CredCopiedToast()
									})
									ui.Button(c.Key("mExp-"+item.ID), m.CredExportEllipsis()).OnClick(func() { a.openExportKey(item) })
								} else if item.KeyID == "" {
									ui.Button(c.Key("mCopyPw-"+item.ID), m.CredCopyPassword()).OnClick(func() { a.copyCredentialPassword(services, item) })
								}
								ui.Button(c.Key("mEdit-"+item.ID), m.CommonEdit()).OnClick(func() { a.editCredential(item, false) })
								ui.Button(c.Key("mDel-"+item.ID), m.CommonDelete()).OnClick(func() { d.draft = item; d.deleting = true })
							})
						}
					})
				})
				ui.Row(c).Gap(6).Wrap().Children(func() {
					ui.Button(c, m.CredImportKey()).OnClick(func() { a.editCredential(store.Credential{IsKey: true}, false) })
					ui.Button(c, m.CredGenerateKey()).OnClick(func() { a.editCredential(store.Credential{IsKey: true}, true) })
					ui.Button(c, m.CredNewIdentity()).OnClick(func() { a.editCredential(store.Credential{}, false) })
					ui.Spacer(c)
					ui.PrimaryButton(c, m.CommonDone()).OnClick(func() { d.open = false })
				})
			}
		})
	})
	if !d.open && a.library == d && !(a.active < 0 && a.vaultSection == "keychain") {
		a.library = nil
	}
}
