package app

import (
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"mygoterm/internal/store"
)

// Saves PNGs of the window into $MGT_FRAMES, to look at; skipped otherwise.
func TestShots(t *testing.T) {
	dir := os.Getenv("MGT_FRAMES")
	if dir == "" {
		t.Skip("MGT_FRAMES not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	a, tt := newTestApp(t)
	ctx := context.Background()

	prod, _ := a.store.SaveGroup(ctx, store.Group{Name: "Production", Username: "deploy", KeyPath: "~/.ssh/prod_ed25519"})
	aws, _ := a.store.SaveGroup(ctx, store.Group{Name: "Tokyo AWS", Parent: prod.ID})
	home, _ := a.store.SaveGroup(ctx, store.Group{Name: "Homelab", Username: "admin"})

	bastion, _ := a.store.Save(ctx, store.Host{Label: "bastion-tokyo", Address: "54.178.10.2", Username: "ops", Color: "Purple", Tags: "jump, aws"})
	prod.JumpID = bastion.ID
	_, _ = a.store.SaveGroup(ctx, prod)

	api, _ := a.store.Save(ctx, store.Host{Label: "prod-api-01", Address: "10.0.12.4", GroupID: aws.ID, Auth: store.AuthGroup, Color: "Red", Tags: "prod, gateway"})
	_, _ = a.store.Save(ctx, store.Host{Label: "prod-db-ro-02", Address: "10.0.12.18", Username: "dba", GroupID: aws.ID, Auth: store.AuthGroup, Color: "Orange", Tags: "prod, postgres"})
	_, _ = a.store.Save(ctx, store.Host{Label: "nas-homelab", Address: "192.168.1.9", GroupID: home.ID, Color: "Green", Tags: "nas, zfs"})
	_, _ = a.store.Save(ctx, store.Host{Label: "sandbox-vps", Address: "203.0.113.45", Username: "ubuntu", Color: "Blue"})
	_ = a.store.RecordConnection(ctx, api.ID)
	_ = a.store.RecordConnection(ctx, bastion.ID)
	_, _ = a.store.SaveForward(ctx, store.ForwardRule{HostID: api.ID, Direction: "Local", Listen: "127.0.0.1:5432", Destination: "db.internal:5432", AutoStart: true})

	a.reload()
	a.expandedGroups = map[string]bool{prod.ID: true}
	a.selected = api.ID
	a.tabs = []*tab{
		{id: 1, host: api, state: tabFailed, err: "dial tcp 10.0.12.4:22: i/o timeout"},
		{id: 2, host: bastion, state: tabConnecting},
	}

	for _, dark := range []bool{false, true} {
		mode := map[bool]string{false: "light", true: "dark"}[dark]
		tt.SetDark(dark)

		// 0: Vault All Hosts (wide browsing, no inspector)
		a.active = -1
		a.sidebarHidden = false
		a.vaultSection = ""
		a.inspectGroup = ""
		a.selected = ""
		tt.Frame()
		save(t, tt.Image(), filepath.Join(dir, mode+"-vault-wide.png"))

		// 1: Vault All Hosts with Host Inspector open
		a.selected = api.ID
		tt.Frame()
		save(t, tt.Image(), filepath.Join(dir, mode+"-vault.png"))

		// 2: Drilled into Group (Production -> Tokyo AWS) with Group Defaults bar & descendant hosts
		a.selectVaultSection(prod.ID)
		tt.Frame()
		save(t, tt.Image(), filepath.Join(dir, mode+"-group.png"))

		// 2: Failed Tab with sidebar auto-collapsed
		a.active = 0
		a.sidebarHidden = true
		tt.Frame()
		save(t, tt.Image(), filepath.Join(dir, mode+"-tab-failed.png"))
	}

	// Dark mode modals
	tt.SetDark(true)
	a.active = -1
	a.sidebarHidden = false
	a.vaultSection = ""
	a.inspectGroup = ""

	a.openSettings()
	tt.Frame()
	save(t, tt.Image(), filepath.Join(dir, "dark-settings.png"))
	a.settings.open = false

	a.commandPalette()
	tt.Frame()
	save(t, tt.Image(), filepath.Join(dir, "dark-palette.png"))
	a.launcher.open = false

	a.editHost(api)
	tt.Frame()
	save(t, tt.Image(), filepath.Join(dir, "dark-form.png"))
	a.form.open = false

	// Simplified Chinese (zh-Hans) dark mode screenshots
	tt.SetLocale("zh-Hans")
	a.locale = "zh-Hans"
	a.active = -1
	a.sidebarHidden = false
	a.vaultSection = ""
	a.inspectGroup = ""
	a.selected = api.ID
	tt.Frame()
	save(t, tt.Image(), filepath.Join(dir, "zh-dark-vault.png"))

	a.selectVaultSection(prod.ID)
	tt.Frame()
	save(t, tt.Image(), filepath.Join(dir, "zh-dark-group.png"))

	a.vaultSection = ""
	a.openSettings()
	tt.Frame()
	save(t, tt.Image(), filepath.Join(dir, "zh-dark-settings.png"))
	a.settings.open = false

	a.commandPalette()
	tt.Frame()
	save(t, tt.Image(), filepath.Join(dir, "zh-dark-palette.png"))
	a.launcher.open = false

	a.editHost(api)
	tt.Frame()
	save(t, tt.Image(), filepath.Join(dir, "zh-dark-form.png"))
	a.form.open = false
}

func save(t *testing.T, img *image.RGBA, path string) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	png.Encode(f, img)
}
