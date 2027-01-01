package host

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"time"
)

// Guest reports deliberately have no free-form diagnostic text.
type GuestManifest struct {
	OS, Arch, AgentVersion, RunnerVersion, RunnerDir string
}
type GuestReport struct {
	Manifest                    GuestManifest
	CPUs                        int
	FreeRAM, TotalRAM, FreeDisk uint64
	Sudo, Docker                bool
	ID, Phase                   string
	ExitCode                    int
}
type GuestReply struct {
	Assignment *Assignment
	Finished   bool
}

type GuestStream struct {
	conn net.Conn
	in   *bufio.Reader
}

func NewGuestStream(c net.Conn) *GuestStream {
	return &GuestStream{c, bufio.NewReaderSize(c, 96<<10)}
}

func (s *GuestStream) Receive(dst any, timeout time.Duration) error {
	if err := s.conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	line, err := s.in.ReadSlice('\n')
	if err != nil {
		return errors.New("guest stream interrupted")
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		return errors.New("invalid guest frame")
	}
	return nil
}

func (s *GuestStream) Send(v any) error {
	if err := s.conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	return json.NewEncoder(s.conn).Encode(v)
}
