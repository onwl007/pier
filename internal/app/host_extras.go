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

func (a *app) buildProbeTarget(h store.Host) (sshx.Target, error) {
	effective, chain, err := a.groups.Route(a.hosts, h)
	if err != nil {
		return sshx.Target{}, err
	}
	target := a.targetWithOrigin(h, effective)
	for _, j := range chain {
		origJump := j
		if orig, ok := a.hostByID(j.ID); ok {
			origJump = orig
		}
		target.Jumps = append(target.Jumps, a.targetWithOrigin(origJump, j))
	}
	return target, nil
}

func (a *app) probeHost(h store.Host) {
	if h.ID == "" {
		return
	}
	if a.probes == nil {
		a.probes = make(map[string]*probeState)
	}
	st := &probeState{checking: true}
	a.probes[h.ID] = st

	// Preserve the injected unit-test hook when set.
	if fn := a.probeFn; fn != nil {
		eff := a.effectiveHost(h)
		dialHost := eff
		if _, chain, err := a.groups.Route(a.hosts, h); err == nil && len(chain) > 0 {
			dialHost = chain[0]
		}
		address := dialHost.Address
		port := cmp.Or(dialHost.Port, 22)
		proxyURL := dialHost.ProxyURL
		if p, ok := a.proxyByID(dialHost.ProxyID); ok {
			proxyURL = p.URL()
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			rtt, err := fn(ctx, address, port, proxyURL)
			a.finishProbe(h.ID, st, rtt, err)
		}()
		return
	}

	target, routeErr := a.buildProbeTarget(h)
	go func() {
		if routeErr != nil {
			a.finishProbe(h.ID, st, 0, routeErr)
			return
		}
		timeout := 5 * time.Second
		if len(target.Jumps) > 0 {
			timeout = 12 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		rtt, err := sshx.ProbeTarget(ctx, target)
		a.finishProbe(h.ID, st, rtt, err)
	}()
}

func (a *app) finishProbe(hostID string, st *probeState, rtt time.Duration, err error) {
	a.post(func() {
		if a.probes[hostID] != st {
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
			hops = append(hops, a.effectiveHost(hop).Target())
		}
		fmt.Fprintf(&b, "    ProxyJump %s\n", strings.Join(hops, ","))
	}
	return b.String()
}
