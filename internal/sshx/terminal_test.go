package sshx

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
)

// A session shows in the terminal plugin as its Conn: what the server
// sends shows on the screen, typing reaches the server, and the terminal's
// size reaches it as a window change.
func TestSessionInTerminal(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("libghostty-vt unavailable: %v", err)
	}
	useTempKnownHosts(t)
	srv := newServer(t, "pw", nil)
	s, err := Connect(context.Background(), Target{Address: srv.addr, Port: srv.port, Username: "me", Password: "pw"}, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	term, err := terminal.New(terminal.Options{Conn: s})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Resize(100, 30)
	term.Send([]byte("typed-in-terminal"))
	deadline := time.Now().Add(15 * time.Second)
	for {
		text := term.Text()
		if strings.Contains(text, "pty 80x24") && strings.Contains(text, "typed-in-terminal") && strings.Contains(text, "size 100x30") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("screen:\n%s", text)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
