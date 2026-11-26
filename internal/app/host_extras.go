package app

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"pier/internal/sshx"
	"pier/internal/store"
)

type probeState struct {
	checking bool
	done     bool
	ok       bool
	rtt      time.Duration
	err      string
}

func (a *app) probeHost(h store.Host) {
	if h.ID == "" {
		return
	}
	if a.probes == nil {
		a.probes = make(map[string]*probeState)
	}
	eff := a.effectiveHost(h)
	// When the host uses a jump chain, probe the first hop (what this device dials directly).
	dialHost := eff
	if _, chain, err := a.groups.Route(a.hosts, h); err == nil && len(chain) > 0 {
		dialHost = chain[0]
	}
	st := &probeState{checking: true}
	a.probes[h.ID] = st
	fn := a.probeFn
	if fn == nil {
		fn = sshx.ProbeTCP
	}
	address := dialHost.Address
	port := cmp.Or(dialHost.Port, 22)
	proxyURL := dialHost.ProxyURL
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		rtt, err := fn(ctx, address, port, proxyURL)
		a.post(func() {
			if a.probes[h.ID] != st {
				return
			}
			st.checking = false
			st.done = true
			if err != nil {
				st.ok = false
				st.err = err.Error()
			} else {
				st.ok = true
				st.rtt = rtt
				st.err = ""
			}
		})
	}()
}

// formatSSHConfigBlock builds a ready-to-paste OpenSSH ~/.ssh/config stanza for h.
func (a *app) formatSSHConfigBlock(h store.Host) string {
	eff := a.effectiveHost(h)
	alias := strings.TrimSpace(h.Label)
	if alias == "" || strings.ContainsAny(alias, " \t") {
		alias = eff.Address
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Host %s\n", alias)
	fmt.Fprintf(&b, "    HostName %s\n", eff.Address)
	if port := cmp.Or(eff.Port, 22); port != 22 {
		fmt.Fprintf(&b, "    Port %d\n", port)
	}
	if eff.Username != "" {
		fmt.Fprintf(&b, "    User %s\n", eff.Username)
	}
	if eff.Auth == store.AuthKey && eff.KeyPath != "" {
		fmt.Fprintf(&b, "    IdentityFile %s\n", eff.KeyPath)
	}
	if eff.ForwardAgent {
		fmt.Fprintf(&b, "    ForwardAgent yes\n")
	}
	if _, chain, err := a.groups.Route(a.hosts, h); err == nil && len(chain) > 0 {
		hops := make([]string, 0, len(chain))
		for _, hop := range chain {
			hops = append(hops, hop.Target())
		}
		fmt.Fprintf(&b, "    ProxyJump %s\n", strings.Join(hops, ","))
	}
	return b.String()
}
