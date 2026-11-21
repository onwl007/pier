package sshx

import (
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode"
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
