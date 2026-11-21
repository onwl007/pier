package sshx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"time"
)

// Forward owns a TCP listener and the connections accepted from it.
type Forward struct {
	Address string
	cancel  context.CancelFunc
	done    chan struct{}
}

func (f *Forward) Stop()                 { f.cancel() }
func (f *Forward) Done() <-chan struct{} { return f.done }

func ValidateForward(direction, listen, destination string) error {
	if direction != "Local" && direction != "Remote" && direction != "Dynamic" {
		return errors.New("choose Local, Remote or Dynamic")
	}
	endpoints := []string{listen}
	if direction != "Dynamic" {
		endpoints = append(endpoints, destination)
	}
	for i, endpoint := range endpoints {
		host, port, err := net.SplitHostPort(endpoint)
		if err != nil || host == "" {
			return fmt.Errorf("enter a host and port for %q", endpoint)
		}
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || (i == 1 && n == 0) {
			return fmt.Errorf("invalid port in %q", endpoint)
		}
	}
	return nil
}

// StartForward binds on this machine for Local or the SSH server for Remote.
// Dialing the destination takes place on the opposite side of the connection.
func (s *Session) StartForward(ctx context.Context, direction, listen, destination string, report func(error)) (*Forward, error) {
	if err := ValidateForward(direction, listen, destination); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	var listener net.Listener
	var err error
	var local net.Dialer
	dial := s.client.DialContext
	if direction == "Remote" {
		listener, err = s.client.Listen("tcp", listen)
		dial = local.DialContext
	} else {
		listener, err = (&net.ListenConfig{}).Listen(ctx, "tcp", listen)
	}
	if err != nil {
		cancel()
		return nil, err
	}
	f := &Forward{Address: listener.Addr().String(), cancel: cancel, done: make(chan struct{})}
	go func() {
		select {
		case <-s.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	go func() {
		defer close(f.done)
		closeListener := sync.OnceFunc(func() { listener.Close() })
		stop := context.AfterFunc(ctx, closeListener)
		var peers sync.WaitGroup
		for {
			peer, err := listener.Accept()
			if err != nil {
				if ctx.Err() == nil && report != nil {
					report(err)
				}
				break
			}
			peers.Go(func() {
				defer peer.Close()
				stopPeer := context.AfterFunc(ctx, func() { peer.Close() })
				defer stopPeer()
				target := destination
				if direction == "Dynamic" {
					peer.SetDeadline(time.Now().Add(30 * time.Second))
					var err error
					target, err = socksDestination(peer)
					if err != nil {
						return
					}
				}
				other, err := dial(ctx, "tcp", target)
				if err != nil {
					if direction == "Dynamic" {
						socksReply(peer, 5)
					}
					if ctx.Err() == nil && report != nil {
						report(err)
					}
					return
				}
				defer other.Close()
				if direction == "Dynamic" {
					if err := socksReply(peer, 0); err != nil {
						return
					}
					peer.SetDeadline(time.Time{})
				}
				shutdown := context.AfterFunc(ctx, func() { peer.Close(); other.Close() })
				defer shutdown()
				var transfers sync.WaitGroup
				copyStream := func(dst, src net.Conn) {
					if _, err := io.Copy(dst, src); err != nil {
						peer.Close()
						other.Close()
						return
					}
					if half, ok := dst.(interface{ CloseWrite() error }); ok {
						half.CloseWrite()
					}
				}
				transfers.Go(func() { copyStream(other, peer) })
				copyStream(peer, other)
				transfers.Wait()
			})
		}
		cancel()
		closeListener()
		stop()
		peers.Wait()
	}()
	return f, nil
}
