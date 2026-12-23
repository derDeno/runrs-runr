package main

import (
	"bufio"
	"crypto/tls"
	"net"
	"sync"
	"time"
)

// The managed port accepts local HTTP administration and webhooks, and HTTPS
// agent traffic using the agent CA. The request router keeps these roles apart.
type sharedListener struct {
	net.Listener
	tls         *tls.Config
	done        chan struct{}
	connections chan net.Conn
	once        sync.Once
}

func sharePort(listener net.Listener, config *tls.Config) net.Listener {
	shared := &sharedListener{Listener: listener, tls: config, done: make(chan struct{}), connections: make(chan net.Conn)}
	go shared.receive()
	return shared
}

func (l *sharedListener) receive() {
	pending := make(chan struct{}, 64)
	for {
		select {
		case pending <- struct{}{}:
		case <-l.done:
			return
		}
		conn, err := l.Listener.Accept()
		if err != nil {
			_ = l.Close()
			return
		}
		go func() {
			defer func() { <-pending }()
			l.classify(conn)
		}()
	}
}

func (l *sharedListener) classify(conn net.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	reader := bufio.NewReader(conn)
	first, err := reader.Peek(1)
	if err != nil {
		_ = conn.Close()
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	var stream net.Conn = &bufferedConnection{Conn: conn, input: reader}
	if first[0] == 0x16 {
		stream = tls.Server(stream, l.tls)
	}
	select {
	case l.connections <- stream:
	case <-l.done:
		_ = stream.Close()
	}
}

func (l *sharedListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.connections:
		return conn, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *sharedListener) Close() error {
	var err error
	l.once.Do(func() {
		close(l.done)
		err = l.Listener.Close()
	})
	return err
}

type bufferedConnection struct {
	net.Conn
	input *bufio.Reader
}

func (c *bufferedConnection) Read(p []byte) (int, error) { return c.input.Read(p) }
