package sshx

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/proxy"
)

// ProxyAuth supplies optional username and password credentials (kept in the
// OS Keychain) for SOCKS5 (RFC 1929) or HTTP CONNECT Basic authentication.
type ProxyAuth struct {
	Username string
	Password string
}

type dialerFunc func(ctx context.Context, network, address string) (net.Conn, error)

func (fn dialerFunc) Dial(network, address string) (net.Conn, error) {
	return fn(context.Background(), network, address)
}

func (fn dialerFunc) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return fn(ctx, network, address)
}

func localTCPDialer() dialerFunc {
	d := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	return d.DialContext
}

// ParseProxy accepts an endpoint without credentials. The URL is saved in
// the host profile, alongside other non-secret connection settings.
func ParseProxy(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "socks5") || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, errors.New("enter a proxy as socks5://host:port or http://host:port")
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 {
		return nil, errors.New("enter a proxy port from 1 to 65535")
	}
	return u, nil
}

// FormatProxyURL builds a canonical socks5://host:port or http://host:port URL.
func FormatProxyURL(protocol, host string, port int) (string, error) {
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	host = strings.TrimSpace(host)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if host == "" || (protocol != "socks5" && protocol != "http") {
		return "", errors.New("choose SOCKS5 or HTTP and enter a proxy host")
	}
	if port < 1 || port > 65535 {
		return "", errors.New("enter a proxy port from 1 to 65535")
	}
	raw := protocol + "://" + net.JoinHostPort(host, strconv.Itoa(port))
	if _, err := ParseProxy(raw); err != nil {
		return "", err
	}
	return raw, nil
}

type proxyConn struct {
	net.Conn
	reader io.Reader
}

func (c *proxyConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

func firstHop(ctx context.Context, address, raw string) (net.Conn, error) {
	return dialThroughProxy(ctx, localTCPDialer(), address, raw, nil)
}

func dialThroughProxy(ctx context.Context, baseDial dialerFunc, address, raw string, auth *ProxyAuth) (net.Conn, error) {
	if raw == "" {
		return baseDial(ctx, "tcp", address)
	}
	u, err := ParseProxy(raw)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if u.Scheme == "socks5" {
		var socksAuth *proxy.Auth
		if auth != nil && (auth.Username != "" || auth.Password != "") {
			socksAuth = &proxy.Auth{User: auth.Username, Password: auth.Password}
		}
		dialer, err := proxy.SOCKS5("tcp", u.Host, socksAuth, baseDial)
		if err != nil {
			return nil, err
		}
		return dialer.(proxy.ContextDialer).DialContext(ctx, "tcp", address)
	}
	if strings.ContainsAny(address, "\r\n\t /") {
		return nil, errors.New("invalid SSH endpoint")
	}
	conn, err := baseDial(ctx, "tcp", u.Host)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	hdr := http.Header{}
	if auth != nil && (auth.Username != "" || auth.Password != "") {
		token := base64.StdEncoding.EncodeToString([]byte(auth.Username + ":" + auth.Password))
		hdr.Set("Proxy-Authorization", "Basic "+token)
	}
	req := http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: address},
		Host:   address,
		Header: hdr,
	}
	if err = req.Write(conn); err != nil {
		conn.Close()
		return nil, err
	}
	reader := bufio.NewReader(io.LimitReader(conn, 64<<10))
	response, err := http.ReadResponse(reader, &req)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if response.StatusCode/100 != 2 {
		conn.Close()
		return nil, fmt.Errorf("HTTP proxy refused CONNECT (status %d)", response.StatusCode)
	}
	if !stop() {
		conn.Close()
		return nil, ctx.Err()
	}
	// The first SSH banner bytes may have arrived with the HTTP headers.
	return &proxyConn{Conn: conn, reader: io.MultiReader(reader, conn)}, nil
}
