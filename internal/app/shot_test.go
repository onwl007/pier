package app

import (
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pkg/sftp"

	"mygoterm/internal/sshx"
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

	api, _ := a.store.Save(ctx, store.Host{
		Label:          "prod-api-01",
		Address:        "10.0.12.4",
		GroupID:        aws.ID,
		Auth:           store.AuthGroup,
		Color:          "Red",
		Tags:           "prod, gateway",
		StartupCommand: "cd /srv/api && tmux attach || tmux",
		Env:            "APP_ENV=production\nLANG=en_US.UTF-8",
		Notes:          "核心网关节点，变更前请先摘除 SLB 流量。",
	})
	_, _ = a.store.Save(ctx, store.Host{Label: "prod-db-ro-02", Address: "10.0.12.18", Username: "dba", GroupID: aws.ID, Auth: store.AuthGroup, Color: "Orange", Tags: "prod, postgres"})
	_, _ = a.store.Save(ctx, store.Host{Label: "nas-homelab", Address: "192.168.1.9", GroupID: home.ID, Color: "Green", Tags: "nas, zfs"})
	_, _ = a.store.Save(ctx, store.Host{Label: "sandbox-vps", Address: "203.0.113.45", Username: "ubuntu", Color: "Blue"})
	_ = a.store.RecordConnection(ctx, api.ID)
	_ = a.store.RecordConnection(ctx, bastion.ID)
	_, _ = a.store.SaveForward(ctx, store.ForwardRule{HostID: api.ID, Direction: "Local", Listen: "127.0.0.1:5432", Destination: "db.internal:5432", AutoStart: true})
	socksFwd, _ := a.store.SaveForward(ctx, store.ForwardRule{HostID: bastion.ID, Direction: "Dynamic", Listen: "127.0.0.1:1080", AutoStart: true})
	_, _ = a.store.SaveForward(ctx, store.ForwardRule{HostID: api.ID, Direction: "Remote", Listen: "0.0.0.0:8080", Destination: "127.0.0.1:3000"})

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
	a.probes = map[string]*probeState{
		api.ID:     {done: true, ok: true, rtt: 18 * time.Millisecond},
		bastion.ID: {done: true, ok: true, rtt: 9 * time.Millisecond},
	}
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

	// Standalone Port Forwards Manager screenshot (Chinese dark mode)
	a.selectVaultSection("forwards")
	a.forwardRuns = map[string]*activeForward{
		socksFwd.ID: {cancel: func() {}, handle: &sshx.Forward{Address: "127.0.0.1:1080"}},
	}
	tt.Frame()
	save(t, tt.Image(), filepath.Join(dir, "zh-dark-forwards-vault.png"))
	a.forwardRuns = nil
	a.selectVaultSection("")

	// Enhanced SFTP dual-pane screenshots (Chinese & English dark mode + Chmod modal)
	now := time.Now()
	sftpTab := &tab{
		id:    99,
		host:  api,
		state: tabConnected,
		files: &fileBrowser{
			visible: true,
			status:  "已完成 3 个文件的传输。",
			local: filePane{
				dir:      "/Users/alex/deploy",
				input:    "/Users/alex/deploy",
				selected: "docker-compose.yml",
				entries: []fileEntry{
					{name: "scripts", dir: true, mode: 0o755, modTime: now.Add(-2 * time.Hour)},
					{name: ".env.prod", size: 642, mode: 0o600, modTime: now.Add(-15 * time.Minute)},
					{name: "docker-compose.yml", size: 3840, mode: 0o644, modTime: now.Add(-30 * time.Minute)},
					{name: "nginx.conf", size: 1920, mode: 0o644, modTime: now.Add(-24 * time.Hour)},
					{name: "release-v2.4.tar.gz", size: 18_432_000, mode: 0o644, modTime: now.Add(-48 * time.Hour)},
				},
			},
			remote: filePane{
				dir:      "/srv/app/production",
				input:    "/srv/app/production",
				selected: "nginx.conf",
				entries: []fileEntry{
					{name: "backups", dir: true, mode: 0o750, modTime: now.Add(-5 * time.Hour)},
					{name: "certs", dir: true, mode: 0o700, modTime: now.Add(-72 * time.Hour)},
					{name: "current", symlink: true, size: 24, mode: 0o777, modTime: now.Add(-1 * time.Hour)},
					{name: "docker-compose.yml", size: 3840, mode: 0o644, modTime: now.Add(-10 * time.Minute)},
					{name: "nginx.conf", size: 2048, mode: 0o644, modTime: now.Add(-20 * time.Minute)},
					{name: "start.sh", size: 812, mode: 0o755, modTime: now.Add(-3 * time.Hour)},
				},
			},
		},
	}
	a.tabs = append(a.tabs, sftpTab)
	a.active = len(a.tabs) - 1
	a.sidebarHidden = true
	a.sftpRunFn = func(context.Context, func(*sftp.Client) error) error { return nil }
	tt.Frame()
	save(t, tt.Image(), filepath.Join(dir, "zh-dark-sftp.png"))

	a.openChmodDialog(sftpTab, true, sftpTab.files.remote.entries[5])
	tt.Frame()
	save(t, tt.Image(), filepath.Join(dir, "zh-dark-sftp-chmod.png"))
	sftpTab.files.dialog = nil

	tt.SetLocale("en")
	a.locale = "en"
	sftpTab.files.status = "Transferred 3 files."
	tt.Frame()
	save(t, tt.Image(), filepath.Join(dir, "dark-sftp.png"))

	// Mobile / compact viewport (390x844) screenshots in Chinese
	tt.SetSize(390, 844)
	tt.SetLocale("zh-Hans")
	a.locale = "zh-Hans"
	a.active = -1
	a.vaultSection = ""
	a.selected = ""
	a.mobileDrawer = false
	a.mobileInspector = false
	tt.Frame()
	save(t, tt.Image(), filepath.Join(dir, "mobile-zh-vault.png"))

	a.active = len(a.tabs) - 1
	sftpTab.files.visible = true
	sftpTab.files.mobilePane = 1
	sftpTab.files.status = "已完成 3 个文件的传输。"
	tt.Frame()
	save(t, tt.Image(), filepath.Join(dir, "mobile-zh-sftp.png"))

	sftpTab.files.visible = false
	a.extraCtrl = true
	tt.Frame()
	save(t, tt.Image(), filepath.Join(dir, "mobile-zh-terminal-keys.png"))
	a.extraCtrl = false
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
