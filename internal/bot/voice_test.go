package bot

import (
	"bytes"
	"encoding/binary"
	"log/slog"
	"net"
	"testing"

	"github.com/disgoorg/disgo/voice"
	"github.com/disgoorg/snowflake/v2"
	"github.com/thomas-vilte/dave-go/session"
)

// TestVoiceSendsLargePackets catches disgo and dave-go versions that together
// drop Opus packets over 512 bytes, which is heard as stuttering.
func TestVoiceSendsLargePackets(t *testing.T) {
	server, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = server.Close() })

	// Answer the IP discovery request that Open sends.
	go func() {
		packet := make([]byte, 74)
		_, addr, err := server.ReadFromUDP(packet)
		if err != nil {
			return
		}
		binary.BigEndian.PutUint16(packet, 2)
		_, _ = server.WriteToUDP(packet, addr)
	}()

	logger := slog.New(slog.DiscardHandler)
	conn := voice.NewUDPConn(
		session.CreateFunc()(logger, "1", nil),
		func(uint32) snowflake.ID { return 1 },
		voice.WithUDPConnLogger(logger),
	)
	port := server.LocalAddr().(*net.UDPAddr).Port
	if _, _, err := conn.Open(t.Context(), "127.0.0.1", port, 1); err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := conn.SetSecretKey(voice.EncryptionModeAEADAES256GCMRTPSize, make([]byte, 32)); err != nil {
		t.Fatalf("SetSecretKey() error = %v", err)
	}

	for _, size := range []int{100, 500, 650, 1200} {
		if _, err := conn.Write(bytes.Repeat([]byte{0xfc}, size)); err != nil {
			t.Errorf("Write(%d bytes) error = %v", size, err)
		}
	}
}
