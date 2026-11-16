package app

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"context"
	"mygoterm/internal/store"
)

// Saves PNGs of the window into $MGT_FRAMES, to look at; skipped otherwise.
func TestShots(t *testing.T) {
	dir := os.Getenv("MGT_FRAMES")
	if dir == "" {
		t.Skip("MGT_FRAMES not set")
	}
	a, tt := newTestApp(t)
	for _, h := range []store.Host{
		{Label: "prod-web-1", Address: "10.0.1.11", Username: "deploy"},
		{Label: "db primary", Address: "db.internal", Username: "postgres", Port: 2222},
		{Address: "pi.local", Username: "pi", Auth: store.AuthKey, KeyPath: "~/.ssh/id_ed25519"},
	} {
		a.store.Save(context.Background(), h)
	}
	a.reload()
	a.selected = a.hosts[1].ID
	a.tabs = []*tab{{id: 1, host: a.hosts[0], state: tabFailed, err: "dial tcp 10.0.1.11:22: i/o timeout"}, {id: 2, host: a.hosts[2], state: tabConnecting}}
	for _, dark := range []bool{false, true} {
		tt.SetDark(dark)
		for i, active := range []int{-1, 0} {
			a.active = active
			tt.Frame()
			save(t, tt.Image(), filepath.Join(dir, map[bool]string{false: "light", true: "dark"}[dark]+string(rune('0'+i))+".png"))
		}
	}
	a.editHost(a.hosts[2])
	tt.Frame()
	save(t, tt.Image(), filepath.Join(dir, "form.png"))
}

func save(t *testing.T, img *image.RGBA, path string) {
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	png.Encode(f, img)
}
