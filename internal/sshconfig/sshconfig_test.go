package sshconfig

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Options resolve as ssh resolves them: the first value wins, Host * and
// options before any Host apply to every alias, Include reads other files
// in place, negated patterns exclude, and Match sections are ignored.
func TestLoad(t *testing.T) {
	home := t.TempDir()
	cfg := filepath.Join(home, ".ssh", "config")
	write(t, cfg, `# comment
Include conf.d/*
User everyone

Host web web2
  HostName 10.0.0.2
  Port=2222
  IdentityFile ~/.ssh/id_web

Host db
  HostName "db.%h.internal"
  ProxyJump web,admin@[fd00::1]:22
  User root

Match host db
  User nobody

Host * !web2
  IdentityFile %d/.ssh/id_default
  Port 22

Host orb
  ProxyCommand /usr/bin/orb ssh-proxy

Host none
  ProxyJump none
`)
	write(t, filepath.Join(home, ".ssh", "conf.d", "extra"), "Host extra\n  HostName extra.example.com\n")

	got, err := Load(cfg, home)
	if err != nil {
		t.Fatal(err)
	}
	want := []Entry{
		{Alias: "extra", HostName: "extra.example.com", User: "everyone", Port: 22, IdentityFile: "~/.ssh/id_default"},
		{Alias: "web", HostName: "10.0.0.2", User: "everyone", Port: 2222, IdentityFile: "~/.ssh/id_web"},
		{Alias: "web2", HostName: "10.0.0.2", User: "everyone", Port: 2222, IdentityFile: "~/.ssh/id_web"},
		{Alias: "db", HostName: "db.db.internal", User: "everyone", Port: 22, IdentityFile: "~/.ssh/id_default", ProxyJump: "web,admin@[fd00::1]:22"},
		{Alias: "orb", User: "everyone", Port: 22, IdentityFile: "~/.ssh/id_default", ProxyCommand: "/usr/bin/orb ssh-proxy"},
		{Alias: "none", User: "everyone", Port: 22, IdentityFile: "~/.ssh/id_default"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got\n%+v\nwant\n%+v", got, want)
	}
}

func TestLoadMissing(t *testing.T) {
	got, err := Load(filepath.Join(t.TempDir(), "nope"), t.TempDir())
	if err != nil || got != nil {
		t.Fatalf("%v, %v", got, err)
	}
}

func TestJumps(t *testing.T) {
	got := Jumps("web, admin@[fd00::1]:2200,ssh://u@h.example:22,fd00::2, bare:x")
	want := []Jump{
		{Host: "web"},
		{User: "admin", Host: "fd00::1", Port: 2200},
		{User: "u", Host: "h.example", Port: 22},
		{Host: "fd00::2"},
		{Host: "bare"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v", got)
	}
}
