package scanner

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

type Scanner interface {
	Scan(context.Context, io.Reader) (clean bool, err error)
}

type ClamAV struct {
	Address          string
	Timeout          time.Duration
	ChunkSize        int
	MaxResponseBytes int
}

func NewClamAV(address string) *ClamAV {
	return &ClamAV{Address: address, Timeout: 30 * time.Second, ChunkSize: 64 * 1024, MaxResponseBytes: 4096}
}

// Ping checks daemon availability using the lightweight clamd protocol command.
func (c *ClamAV) Ping(ctx context.Context) error {
	if c == nil || c.Address == "" {
		return errors.New("clamav: empty address")
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(dialCtx, "tcp", c.Address)
	if err != nil {
		return fmt.Errorf("clamav: ping connect: %w", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return fmt.Errorf("clamav: ping deadline: %w", err)
	}
	if err := writeAll(conn, []byte("zPING\x00")); err != nil {
		return scanErr(ctx, "ping write", err)
	}
	limit := c.MaxResponseBytes
	if limit <= 0 || limit > 64*1024 {
		limit = 4096
	}
	response := make([]byte, 0, 16)
	var one [1]byte
	for len(response) < limit {
		n, err := conn.Read(one[:])
		if n > 0 {
			if one[0] == 0 || one[0] == '\n' {
				break
			}
			response = append(response, one[0])
		}
		if err != nil {
			return scanErr(ctx, "ping response", err)
		}
	}
	if strings.TrimSpace(string(response)) != "PONG" {
		return fmt.Errorf("clamav: unexpected ping response: %q", response)
	}
	return nil
}

func (c *ClamAV) Scan(ctx context.Context, source io.Reader) (bool, error) {
	if c == nil || c.Address == "" {
		return false, errors.New("clamav: empty address")
	}
	if source == nil {
		return false, errors.New("clamav: nil source")
	}
	chunkSize := c.ChunkSize
	if chunkSize <= 0 || chunkSize > 1024*1024 {
		chunkSize = 64 * 1024
	}
	maxResponse := c.MaxResponseBytes
	if maxResponse <= 0 || maxResponse > 64*1024 {
		maxResponse = 4096
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(dialCtx, "tcp", c.Address)
	if err != nil {
		return false, fmt.Errorf("clamav: connect: %w", err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return false, fmt.Errorf("clamav: deadline: %w", err)
	}
	if err := writeAll(conn, []byte("zINSTREAM\x00")); err != nil {
		return false, scanErr(ctx, "write command", err)
	}
	buf := make([]byte, chunkSize)
	for {
		n, readErr := source.Read(buf)
		if n > 0 {
			var frame [4]byte
			binary.BigEndian.PutUint32(frame[:], uint32(n))
			if err := writeAll(conn, frame[:]); err != nil {
				return false, scanErr(ctx, "write frame", err)
			}
			if err := writeAll(conn, buf[:n]); err != nil {
				return false, scanErr(ctx, "write payload", err)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return false, fmt.Errorf("clamav: read input: %w", readErr)
		}
		if n == 0 {
			return false, io.ErrNoProgress
		}
	}
	if err := writeAll(conn, []byte{0, 0, 0, 0}); err != nil {
		return false, scanErr(ctx, "write terminator", err)
	}
	response := make([]byte, 0, 128)
	var one [1]byte
	for len(response) < maxResponse {
		n, err := conn.Read(one[:])
		if n > 0 {
			if one[0] == 0 || one[0] == '\n' {
				break
			}
			response = append(response, one[0])
		}
		if err != nil {
			return false, scanErr(ctx, "read response", err)
		}
	}
	if len(response) == 0 || len(response) >= maxResponse {
		return false, errors.New("clamav: empty or oversized response")
	}
	line := strings.TrimSpace(string(response))
	if strings.HasSuffix(line, ": OK") {
		return true, nil
	}
	if strings.HasSuffix(line, " FOUND") {
		return false, nil
	}
	return false, fmt.Errorf("clamav: daemon error: %q", line)
}

func writeAll(w io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := w.Write(p)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}
func scanErr(ctx context.Context, op string, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("clamav: %s: %w", op, ctx.Err())
	}
	return fmt.Errorf("clamav: %s: %w", op, err)
}
