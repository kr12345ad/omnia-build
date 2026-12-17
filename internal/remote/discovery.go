package remote

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DiscoveryPort is the UDP port used for LAN pairing-host discovery.
	DiscoveryPort = 39576
	// DiscoveryTimeout is the default time to wait for a discovery reply.
	DiscoveryTimeout = 1800 * time.Millisecond

	discoveryMagic        = "OMNIA_PAIR"
	discoveryResendPeriod = 300 * time.Millisecond
)

// DiscoveryHost is a running UDP pairing-discovery responder.
type DiscoveryHost interface{ Close() }

type discoveryReply struct {
	URL   string `json:"url"`
	Nonce string `json:"nonce"`
	MAC   string `json:"mac"`
}

type udpDiscoveryHost struct {
	conn   *net.UDPConn
	lookup func(codeHash string) (code, url string, ok bool)

	closeOnce sync.Once
	wg        sync.WaitGroup
}

// StartPairingDiscovery starts a UDP responder on port (default DiscoveryPort
// when port <= 0). Probes formatted "OMNIA_PAIR <nonce> <codeHash>" are
// answered with a JSON reply carrying the host URL, nonce, and MAC computed by
// PairingDiscoveryMAC.
func StartPairingDiscovery(port int, lookup func(codeHash string) (code, url string, ok bool)) (DiscoveryHost, error) {
	if port <= 0 {
		port = DiscoveryPort
	}
	if lookup == nil {
		return nil, errors.New("pairing discovery lookup is required")
	}
	lc := net.ListenConfig{Control: reuseAddrControl}
	pc, err := lc.ListenPacket(context.Background(), "udp4", net.JoinHostPort("0.0.0.0", strconv.Itoa(port)))
	if err != nil {
		return nil, fmt.Errorf("listen for pairing discovery on udp/%d: %w", port, err)
	}
	udpConn, ok := pc.(*net.UDPConn)
	if !ok {
		_ = pc.Close()
		return nil, errors.New("pairing discovery listener is not a UDP socket")
	}
	h := &udpDiscoveryHost{conn: udpConn, lookup: lookup}
	h.wg.Add(1)
	go h.serve()
	return h, nil
}

func (h *udpDiscoveryHost) serve() {
	defer h.wg.Done()
	buf := make([]byte, 2048)
	for {
		n, addr, err := h.conn.ReadFromUDP(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return
		}
		h.handlePacket(buf[:n], addr)
	}
}

func (h *udpDiscoveryHost) handlePacket(data []byte, addr *net.UDPAddr) {
	fields := strings.Fields(string(data))
	if len(fields) != 3 || fields[0] != discoveryMagic {
		return
	}
	nonce := fields[1]
	codeHash := strings.ToLower(fields[2])
	if nonce == "" || len(codeHash) != 64 {
		return
	}
	code, url, ok := h.lookup(codeHash)
	if !ok || code == "" || url == "" {
		return
	}
	reply := discoveryReply{
		URL:   url,
		Nonce: nonce,
		MAC:   PairingDiscoveryMAC(code, nonce, url),
	}
	payload, err := json.Marshal(reply)
	if err != nil {
		return
	}
	_, _ = h.conn.WriteToUDP(payload, addr)
}

// Close stops the discovery responder.
func (h *udpDiscoveryHost) Close() {
	h.closeOnce.Do(func() {
		_ = h.conn.Close()
		h.wg.Wait()
	})
}

func randomHex(nBytes int) string {
	if nBytes <= 0 {
		nBytes = 16
	}
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		// Fall back to time-derived bytes; only used for tests/unlikely
		// entropy failures and still unique enough per process.
		now := time.Now().UnixNano()
		for i := range buf {
			buf[i] = byte(now >> (uint(i%8) * 8))
			now = now*6364136223846793005 + 1442695040888963407
		}
	}
	return hex.EncodeToString(buf)
}

// discoveryTargets returns the broadcast/loopback/interface addresses probed
// during discovery.
func discoveryTargets(port int) []*net.UDPAddr {
	seen := make(map[string]bool)
	var out []*net.UDPAddr
	add := func(ip net.IP) {
		if ip == nil {
			return
		}
		ip4 := ip.To4()
		if ip4 == nil {
			return
		}
		key := ip4.String()
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, &net.UDPAddr{IP: ip4, Port: port})
	}
	add(net.IPv4bcast)
	add(net.IPv4(127, 0, 0, 1))
	ifaces, err := net.Interfaces()
	if err == nil {
		for _, iface := range ifaces {
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, addr := range addrs {
				ipNet, ok := addr.(*net.IPNet)
				if !ok {
					continue
				}
				ip4 := ipNet.IP.To4()
				if ip4 == nil {
					continue
				}
				add(ip4)
				if iface.Flags&net.FlagBroadcast != 0 && len(ipNet.Mask) == net.IPv4len {
					bcast := make(net.IP, net.IPv4len)
					for i := 0; i < net.IPv4len; i++ {
						bcast[i] = ip4[i] | ^ipNet.Mask[i]
					}
					add(bcast)
				}
			}
		}
	}
	return out
}

// DiscoverPairingHost broadcasts a discovery probe for code and waits up to
// timeout for a verified response. It returns ("", nil) when no host answers.
func DiscoverPairingHost(ctx context.Context, code string, timeout time.Duration, port int) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	normalized := NormalizePairingCode(code)
	if normalized == "" {
		return "", errors.New("invalid pairing code")
	}
	codeHash := PairingCodeHash(normalized)
	if timeout <= 0 {
		timeout = DiscoveryTimeout
	}
	if port <= 0 {
		port = DiscoveryPort
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		return "", fmt.Errorf("open discovery socket: %w", err)
	}
	defer conn.Close()

	nonce := randomHex(16)
	probe := []byte(fmt.Sprintf("%s %s %s", discoveryMagic, nonce, codeHash))
	targets := discoveryTargets(port)

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()

	sendProbe := func() {
		for _, target := range targets {
			_, _ = conn.WriteToUDP(probe, target)
		}
	}
	sendProbe()
	deadline := time.Now().Add(timeout)
	nextResend := time.Now().Add(discoveryResendPeriod)
	buf := make([]byte, 2048)

	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		now := time.Now()
		if !now.Before(deadline) {
			return "", nil
		}
		readDeadline := deadline
		if nextResend.Before(readDeadline) {
			readDeadline = nextResend
		}
		_ = conn.SetReadDeadline(readDeadline)
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				if !time.Now().Before(deadline) {
					return "", nil
				}
				if !time.Now().Before(nextResend) {
					sendProbe()
					nextResend = time.Now().Add(discoveryResendPeriod)
				}
				continue
			}
			if errors.Is(err, net.ErrClosed) {
				return "", nil
			}
			return "", fmt.Errorf("read discovery reply: %w", err)
		}
		var reply discoveryReply
		if err := json.Unmarshal(buf[:n], &reply); err != nil {
			continue
		}
		if reply.Nonce != nonce || strings.TrimSpace(reply.URL) == "" {
			continue
		}
		expected := PairingDiscoveryMAC(normalized, nonce, reply.URL)
		got := strings.ToLower(strings.TrimSpace(reply.MAC))
		if subtle.ConstantTimeCompare([]byte(expected), []byte(got)) != 1 {
			continue
		}
		return reply.URL, nil
	}
}
