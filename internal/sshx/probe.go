package sshx

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/crypto/ssh"
)

// ParseEnv parses newline-separated KEY=VALUE environment entries, skipping
// blank lines, comments starting with #, and invalid variable names.
func ParseEnv(raw string) map[string]string {
	var out map[string]string
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if !validEnvKey(k) {
			continue
		}
		if out == nil {
			out = make(map[string]string)
		}
		out[k] = strings.TrimSpace(v)
	}
	return out
}

func validEnvKey(k string) bool {
	if k == "" {
		return false
	}
	for i, r := range k {
		if i == 0 && unicode.IsDigit(r) {
			return false
		}
		if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// ProbeTCP measures TCP reachability and handshake latency to address:port
// (optionally through an HTTP or SOCKS5 first-hop proxy).
func ProbeTCP(ctx context.Context, address string, port int, proxyURL string) (time.Duration, error) {
	address = strings.TrimSpace(address)
	if address == "" {
		return 0, errors.New("host address is empty")
	}
	if port <= 0 || port > 65535 {
		port = 22
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	endpoint := net.JoinHostPort(address, strconv.Itoa(port))
	start := time.Now()
	conn, err := firstHop(ctx, endpoint, proxyURL)
	if err != nil {
		return 0, err
	}
	_ = conn.Close()
	return time.Since(start), nil
}

// ProbeTarget measures end-to-end reachability and latency to t across its
// full jump host chain and any first-hop or mid-chain HTTP/SOCKS5 proxies.
func ProbeTarget(ctx context.Context, t Target) (time.Duration, error) {
	t.Address = strings.TrimSpace(t.Address)
	if t.Address == "" {
		return 0, errors.New("host address is empty")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	t.Jumps = slices.Clone(t.Jumps)
	prepareHopProxies(&t)
	start := time.Now()
	var jumps []*ssh.Client
	defer func() {
		for _, c := range slices.Backward(jumps) {
			c.Close()
		}
	}()
	var via *ssh.Client
	for _, j := range t.Jumps {
		c, err := dialClient(ctx, via, j)
		if err != nil {
			return 0, fmt.Errorf("jump host %s: %w", j.Name(), err)
		}
		jumps = append(jumps, c)
		via = c
	}
	conn, err := dialEndpoint(ctx, via, t)
	if err != nil {
		if len(jumps) > 0 {
			return 0, fmt.Errorf("%s (through %d jump hosts): %w", t.Name(), len(jumps), err)
		}
		return 0, err
	}
	_ = conn.Close()
	return time.Since(start), nil
}
