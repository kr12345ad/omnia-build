package remote

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

func freeUDPPort(t *testing.T) int {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("reserve UDP port: %v", err)
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	_ = conn.Close()
	return port
}

func TestDiscoveryHashMAC(t *testing.T) {
	if len(PairingCodeHash("ABCDEF-GH")) != 64 {
		t.Fatal("pairing hash should be 64 hex chars")
	}
	mac := PairingDiscoveryMAC("ABCDEF-GH", "abc", "http://127.0.0.1:1")
	if len(mac) != 64 {
		t.Fatalf("mac length = %d, want 64", len(mac))
	}
	if mac != PairingDiscoveryMAC("abcdefgh", "abc", "http://127.0.0.1:1") {
		t.Fatal("MAC should match across code normalization")
	}
	if mac == PairingDiscoveryMAC("ABCDEF-GH", "abd", "http://127.0.0.1:1") {
		t.Fatal("MAC should depend on nonce")
	}
}

func TestPairingDiscoveryLoopback(t *testing.T) {
	port := freeUDPPort(t)
	code := "ABCDEF-GH"
	const wantURL = "http://127.0.0.1:45678"
	wantHash := PairingCodeHash(code)

	host, err := StartPairingDiscovery(port, func(codeHash string) (string, string, bool) {
		if codeHash == wantHash {
			return code, wantURL, true
		}
		return "", "", false
	})
	if err != nil {
		t.Fatalf("StartPairingDiscovery: %v", err)
	}
	defer host.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	got, err := DiscoverPairingHost(ctx, code, 1500*time.Millisecond, port)
	if err != nil {
		t.Fatalf("DiscoverPairingHost: %v", err)
	}
	if got != wantURL {
		t.Fatalf("DiscoverPairingHost = %q, want %q", got, wantURL)
	}

	// A different code hash is not answered; discovery times out with ("", nil).
	otherCode := "ABCDEF-GJ"
	otherHash := PairingCodeHash(otherCode)
	host2, err := StartPairingDiscovery(freeUDPPort(t), func(codeHash string) (string, string, bool) {
		if codeHash == otherHash {
			return otherCode, "http://127.0.0.1:1", true
		}
		return "", "", false
	})
	if err != nil {
		t.Fatalf("StartPairingDiscovery(second): %v", err)
	}
	defer host2.Close()

	// Query the first host's port with a code it does not know.
	start := time.Now()
	got, err = DiscoverPairingHost(ctx, "ZZZZ-ZZZZ", 200*time.Millisecond, port)
	if err != nil {
		t.Fatalf("DiscoverPairingHost(unknown code): %v", err)
	}
	if got != "" {
		t.Fatalf("DiscoverPairingHost(unknown code) = %q, want empty", got)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("discovery timeout took too long: %v", elapsed)
	}

	// No listener on an unused port -> ("", nil).
	unusedPort := freeUDPPort(t)
	got, err = DiscoverPairingHost(ctx, code, 150*time.Millisecond, unusedPort)
	if err != nil {
		t.Fatalf("DiscoverPairingHost(no host): %v", err)
	}
	if got != "" {
		t.Fatalf("DiscoverPairingHost(no host) = %q, want empty", got)
	}
}

func TestPairingDiscoveryValidation(t *testing.T) {
	if _, err := StartPairingDiscovery(freeUDPPort(t), nil); err == nil {
		t.Fatal("StartPairingDiscovery accepted nil lookup")
	}
	if _, err := DiscoverPairingHost(context.Background(), "bad", 50*time.Millisecond, 1); err == nil || !strings.Contains(err.Error(), "invalid pairing code") {
		t.Fatalf("DiscoverPairingHost(invalid code) = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := DiscoverPairingHost(ctx, "ABCDEF-GH", time.Second, freeUDPPort(t)); err == nil {
		t.Fatal("DiscoverPairingHost(canceled ctx) returned nil error")
	}
}
