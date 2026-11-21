package sshx

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"slices"
	"strconv"
)

// socksDestination negotiates an unauthenticated SOCKS5 CONNECT request.
// Read exactly the handshake bytes: clients may already have sent payload.
func socksDestination(peer net.Conn) (string, error) {
	var header [4]byte
	if _, err := io.ReadFull(peer, header[:2]); err != nil {
		return "", err
	}
	if header[0] != 5 {
		return "", errors.New("expected SOCKS5")
	}
	methods := make([]byte, int(header[1]))
	if _, err := io.ReadFull(peer, methods); err != nil {
		return "", err
	}
	if !slices.Contains(methods, 0) {
		peer.Write([]byte{5, 255})
		return "", errors.New("SOCKS client requires authentication")
	}
	if _, err := peer.Write([]byte{5, 0}); err != nil {
		return "", err
	}
	if _, err := io.ReadFull(peer, header[:]); err != nil {
		return "", err
	}
	if header[0] != 5 || header[2] != 0 {
		return "", errors.New("invalid SOCKS5 request")
	}
	if header[1] != 1 {
		socksReply(peer, 7)
		return "", errors.New("only SOCKS CONNECT is supported")
	}
	var size int
	switch header[3] {
	case 1:
		size = net.IPv4len
	case 4:
		size = net.IPv6len
	case 3:
		var length [1]byte
		if _, err := io.ReadFull(peer, length[:]); err != nil {
			return "", err
		}
		size = int(length[0])
	default:
		socksReply(peer, 8)
		return "", errors.New("unsupported SOCKS address type")
	}
	if size == 0 {
		socksReply(peer, 8)
		return "", errors.New("empty SOCKS hostname")
	}
	addr := make([]byte, size+2)
	if _, err := io.ReadFull(peer, addr); err != nil {
		return "", err
	}
	host := string(addr[:size])
	if header[3] != 3 {
		host = net.IP(addr[:size]).String()
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(addr[size:])))), nil
}

func socksReply(peer net.Conn, status byte) error {
	_, err := peer.Write([]byte{5, status, 0, 1, 0, 0, 0, 0, 0, 0})
	return err
}
