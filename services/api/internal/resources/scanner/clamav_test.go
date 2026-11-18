package scanner

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func fakeClamd(t *testing.T, response string, verify func(*testing.T, net.Conn)) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		if verify != nil {
			verify(t, conn)
		} else {
			cmd := make([]byte, len("zINSTREAM\x00"))
			if _, err := io.ReadFull(conn, cmd); err != nil {
				return
			}
			for {
				var h [4]byte
				if _, err := io.ReadFull(conn, h[:]); err != nil {
					return
				}
				n := int(h[0])<<24 | int(h[1])<<16 | int(h[2])<<8 | int(h[3])
				if n == 0 {
					break
				}
				if _, err := io.CopyN(io.Discard, conn, int64(n)); err != nil {
					return
				}
			}
		}
		_, _ = io.WriteString(conn, response)
	}()
	return ln.Addr().String()
}

func TestClamAVScanReplies(t *testing.T) {
	cases := []struct {
		name, reply string
		wantClean   bool
		wantErr     bool
	}{
		{"clean", "stream: OK\x00", true, false},
		{"infected", "stream: Eicar-Test-Signature FOUND\x00", false, false},
		{"daemon error", "stream: ERROR\x00", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			addr := fakeClamd(t, tc.reply, nil)
			c := NewClamAV(addr)
			clean, err := c.Scan(context.Background(), strings.NewReader("payload"))
			if clean != tc.wantClean {
				t.Fatalf("clean=%v want %v", clean, tc.wantClean)
			}
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
		})
	}
}

func TestClamAVPingChecksDaemonWithoutScanning(t *testing.T) {
	addr := fakeClamd(t, "PONG\x00", func(t *testing.T, conn net.Conn) {
		command := make([]byte, len("zPING\x00"))
		if _, err := io.ReadFull(conn, command); err != nil {
			t.Errorf("read PING command: %v", err)
			return
		}
		if string(command) != "zPING\x00" {
			t.Errorf("command=%q, want zPING NUL framing", command)
		}
	})
	if err := NewClamAV(addr).Ping(context.Background()); err != nil {
		t.Fatalf("healthy clamd ping failed: %v", err)
	}
}

func TestClamAVSendsBoundedINSTREAMFramesAndTerminator(t *testing.T) {
	addr := fakeClamd(t, "stream: OK\x00", func(t *testing.T, conn net.Conn) {
		if err := readFrame(conn, "zINSTREAM\x00"); err != nil {
			t.Errorf("command: %v", err)
			return
		}
		if err := readFrame(conn, "abc"); err != nil {
			t.Errorf("payload: %v", err)
			return
		}
		if err := readFrame(conn, "def"); err != nil {
			t.Errorf("payload: %v", err)
			return
		}
		if err := readFrame(conn, ""); err != nil {
			t.Errorf("terminator: %v", err)
		}
	})
	c := NewClamAV(addr)
	c.ChunkSize = 3
	clean, err := c.Scan(context.Background(), strings.NewReader("abcdef"))
	if err != nil || !clean {
		t.Fatalf("Scan()=(%v,%v)", clean, err)
	}
}

func readFrame(conn net.Conn, want string) error {
	var hdr [4]byte
	if want == "zINSTREAM\x00" {
		got := make([]byte, len(want))
		if _, err := io.ReadFull(conn, got); err != nil {
			return err
		}
		if string(got) != want {
			return errors.New("wrong command")
		}
		return nil
	}
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return err
	}
	n := int(hdr[0])<<24 | int(hdr[1])<<16 | int(hdr[2])<<8 | int(hdr[3])
	got := make([]byte, n)
	if _, err := io.ReadFull(conn, got); err != nil {
		return err
	}
	if string(got) != want {
		return errors.New("wrong frame payload")
	}
	return nil
}

func TestClamAVCancellation(t *testing.T) {
	addr := fakeClamd(t, "", func(t *testing.T, conn net.Conn) { _, _ = io.Copy(io.Discard, conn) })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := NewClamAV(addr).Scan(ctx, strings.NewReader("payload"))
	if err == nil {
		t.Fatal("expected canceled scan to fail closed")
	}
}

func TestClamAVUnavailableFailsClosed(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	clean, err := NewClamAV(addr).Scan(context.Background(), strings.NewReader("x"))
	if err == nil || clean {
		t.Fatalf("Scan()=(%v,%v), want failure closed", clean, err)
	}
}
