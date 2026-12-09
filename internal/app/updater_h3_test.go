package app

import (
	"errors"
	"net"
	"testing"

	quic "github.com/refraction-networking/uquic"
)

// TestH3ConnCloseReleasesSocket 验证 h3Conn.close 立即关闭底层 UDP 套接字与 QUIC 传输，重复调用安全
func TestH3ConnCloseReleasesSocket(t *testing.T) {
	socket, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	transport := &quic.Transport{Conn: socket}
	c := &h3Conn{transport: transport, socket: socket}
	c.close()
	c.close()

	buf := make([]byte, 16)
	_, _, err = socket.ReadFromUDP(buf)
	if !errors.Is(err, net.ErrClosed) {
		t.Fatalf("socket ReadFromUDP err = %v, want net.ErrClosed", err)
	}
}
