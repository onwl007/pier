package app

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/argon2"

	"mygoterm/internal/platform"
	"mygoterm/internal/store"
)

const lockKey = "app-lock:verifier:v1"
const lockSaltSize = 16
const lockHashSize = 32
const verifierSize = lockSaltSize + lockHashSize

type applicationLock struct {
	biometric                          platform.BiometricAuth
	useTouchID                         bool
	secrets                            store.Secrets
	verifier                           []byte
	locked, unreadable, settings, busy bool
	password, confirmation, err        string
}

func (a *app) readAppLock() {
	l := &a.lock
	l.locked, l.busy = true, true
	secrets, bio := l.secrets, l.biometric
	plat := a.platform()
	go func() {
		if bio == nil {
			bio, _ = plat.Biometric()
		}
		if bio != nil {
			if ok, err := bio.Available(); err != nil || !ok {
				bio = nil
			}
		}
		v, err := secrets.Get(lockKey)
		if errors.Is(err, mygo.ErrSecretNotFound) {
			v, err = nil, nil
		} else if err == nil && len(v) != verifierSize && !(len(v) == verifierSize+1 && v[verifierSize] == 1) {
			err = errors.New("invalid app lock verifier")
		}
		a.post(func() {
			l.biometric = bio
			l.busy = false
			l.unreadable = err != nil
			if err != nil {
				l.err = err.Error()
				return
			}
			l.err = ""
			l.verifier = v
			l.locked = v != nil
			if !l.locked {
				a.loadUnlockedData()
			}
		})
	}()
}

func (a *app) loadUnlockedData() {
	if a.store != nil {
		a.loadSettings()
		a.reload()
	}
}

func (a *app) lockNow() {
	l := &a.lock
	if len(l.verifier) == 0 || l.busy || l.locked {
		return
	}
	l.locked = true
	l.settings = false
	l.password, l.confirmation, l.err = "", "", ""
}

// The salt and digest live together in the device keychain. The app lock
// is independent of passwords used to encrypt portable backups.
func (a *app) submitAppLock() {
	l := &a.lock
	if l.busy || l.unreadable || l.password == "" {
		return
	}
	m := a.msg(nil)
	enabling := !l.locked && l.verifier == nil
	if enabling && l.password != l.confirmation {
		l.err = m.LockErrMismatch()
		return
	}
	password := []byte(l.password)
	l.password, l.confirmation, l.err = "", "", ""
	l.busy = true
	verifier, secrets, unlocking := l.verifier, l.secrets, l.locked
	useTouchID := l.biometric != nil && l.useTouchID
	incorrectMsg := m.LockErrIncorrect()
	go func() {
		defer clear(password)
		var err error
		if enabling {
			verifier = make([]byte, lockSaltSize, lockSaltSize+lockHashSize)
			rand.Read(verifier)
			verifier = append(verifier, argon2.IDKey(password, verifier, 3, 64*1024, 2, lockHashSize)...)
			if useTouchID {
				verifier = append(verifier, 1)
			}
			err = secrets.Set(lockKey, verifier)
		} else {
			hash := argon2.IDKey(password, verifier[:lockSaltSize], 3, 64*1024, 2, lockHashSize)
			if subtle.ConstantTimeCompare(hash, verifier[lockSaltSize:verifierSize]) != 1 {
				err = errors.New(incorrectMsg)
			} else if !unlocking {
				err = secrets.Delete(lockKey)
				verifier = nil
			}
			clear(hash)
		}
		a.post(func() {
			l.busy = false
			if err != nil {
				l.err = err.Error()
				return
			}
			l.verifier = verifier
			l.settings, l.locked = false, false
			if unlocking {
				a.loadUnlockedData()
			}
		})
	}()
}

func (a *app) unlockWithTouchID() {
	l := &a.lock
	if !l.locked || l.unreadable || l.busy || len(l.verifier) != verifierSize+1 || l.biometric == nil {
		return
	}
	l.busy = true
	bio := l.biometric
	touchErr := a.msg(nil).LockErrTouchID()
	go func() {
		ok, err := bio.Authenticate(context.Background())
		a.post(func() {
			l.busy = false
			if err != nil || !ok {
				l.err = touchErr
				return
			}
			l.locked = false
			l.password, l.err = "", ""
			a.loadUnlockedData()
		})
	}()
}

func (a *app) lockFields(c *ui.Context) {
	l := &a.lock
	t := c.Theme()
	p := palette(t)
	m := a.msg(c)
	title, action := m.LockEnableTitle(), m.LockEnableAction()
	sub := m.LockEnableSub()
	if l.locked {
		title, action = m.LockLockedTitle(), m.LockUnlockAction()
		sub = m.LockLockedSub()
	} else if l.verifier != nil {
		title, action = m.LockDisableTitle(), m.LockDisableAction()
		sub = m.LockDisableSub()
	}
	box := ui.Column(c).Width(360).Gap(12)
	if l.locked {
		box.Padding(24).Radius(12).Background(p.elevated).Border(1, p.border)
	}
	box.Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(36, 36).Radius(10).Background(p.accentSoft).Center().Shrink(0).Children(func() {
				glyph(c, "lock", iconLock, 17, t.Accent)
			})
			ui.Column(c).Grow(1).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(16).FontWeight(600)
				ui.Text(c, sub).FontSize(11.5).TextColor(t.TextMuted)
			})
		})
		if l.err != "" {
			ui.Text(c, l.err).FontSize(12).TextColor(t.Danger)
		}
		if l.unreadable {
			ui.Button(c, m.LockRetryKeychain()).Disabled(l.busy).OnClick(a.readAppLock)
			return
		}
		if l.locked && l.verifier == nil {
			ui.Row(c).Padding(10).Center().Children(func() { ui.Spinner(c) })
			return
		}
		input := ui.TextInput(c.Key("lock-password"), &l.password).Label(m.LockMasterPassword()).Placeholder(m.LockMasterPassword()).Password().AutoFocus().Disabled(l.busy)
		if l.verifier == nil {
			ui.TextInput(c.Key("lock-confirm"), &l.confirmation).Label(m.LockConfirmMaster()).Placeholder(m.LockConfirmMaster()).Password().Disabled(l.busy).OnSubmit(a.submitAppLock)
			if l.biometric != nil {
				ui.Checkbox(c, &l.useTouchID, m.LockAllowTouchID()).Disabled(l.busy)
			}
		} else {
			input.OnSubmit(a.submitAppLock)
		}
		if l.locked && len(l.verifier) == verifierSize+1 && l.biometric != nil {
			ui.Button(c, m.LockUseTouchID()).Disabled(l.busy).OnClick(a.unlockWithTouchID)
		}
		ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
			if !l.locked {
				ui.Button(c, m.CommonCancel()).Disabled(l.busy).OnClick(func() { l.settings = false; l.password, l.confirmation = "", "" })
			}
			ui.PrimaryButton(c, action).Disabled(l.busy || l.password == "").OnClick(a.submitAppLock)
		})
	})
}
