// Package quicutil opens QUIC connections for measurement modules (quic and
// DNS over QUIC) on a UDP socket that can only reach the Guard-approved
// address, and classifies QUIC errors.
package quicutil

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"time"

	quicgo "github.com/quic-go/quic-go"

	"github.com/tjorvenhu/netpulse/agent/internal/modules/quic/modutil"
	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

var errRefused = errors.New("connection refused (ICMP port unreachable)")

// Session is an established QUIC connection with its socket.
type Session struct {
	Conn *quicgo.Conn
	// Handshake is the time from the first packet to the completed handshake.
	Handshake time.Duration

	udp *modutil.UDPConn
	tr  *quicgo.Transport
}

// Dial performs a QUIC handshake with dst. The UDP socket is connected to
// dst through the Guard, so no packet of this connection can go elsewhere,
// not even after a server-initiated migration or a preferred address.
//
// On failure the returned Session is still non-nil when a socket was opened,
// so the caller can account for the bytes; Conn is nil then.
func Dial(ctx context.Context, g *netguard.Guard, dst netip.AddrPort, tlsConf *tls.Config, deadline time.Time) (*Session, protocol.ErrorClass, error) {
	udp, err := modutil.DialUDP(ctx, g, dst)
	if err != nil {
		return nil, modutil.Classify(err, protocol.ErrQUICHandshake), err
	}
	s := &Session{udp: udp}

	remaining := time.Until(deadline)
	if remaining <= 0 {
		return s, protocol.ErrTimeout, context.DeadlineExceeded
	}
	dialCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	dialCtx, cancelDeadline := context.WithDeadline(dialCtx, deadline)
	defer cancelDeadline()
	udp.OnRefused(func() { cancel(errRefused) })

	s.tr = &quicgo.Transport{Conn: udp.PacketConn()}
	conf := &quicgo.Config{
		HandshakeIdleTimeout: remaining,
		MaxIdleTimeout:       remaining + time.Second,
		// Small windows: a measurement reads at most 64 KiB.
		InitialStreamReceiveWindow:     64 << 10,
		MaxStreamReceiveWindow:         128 << 10,
		InitialConnectionReceiveWindow: 128 << 10,
		MaxConnectionReceiveWindow:     256 << 10,
		MaxIncomingStreams:             -1,
		MaxIncomingUniStreams:          8, // HTTP/3 control and QPACK streams
	}
	start := time.Now()
	conn, err := s.tr.Dial(dialCtx, net.UDPAddrFromAddrPort(dst), tlsConf, conf)
	s.Handshake = time.Since(start)
	if err != nil {
		if udp.Refused() {
			return s, protocol.ErrConnRefused, errRefused
		}
		return s, Classify(err), err
	}
	s.Conn = conn
	return s, protocol.ErrNone, nil
}

// Refused reports whether the peer answered with ICMP port unreachable.
func (s *Session) Refused() bool { return s != nil && s.udp != nil && s.udp.Refused() }

// BytesSent estimates the bytes sent, IP and UDP headers included.
func (s *Session) BytesSent() int64 {
	if s == nil || s.udp == nil {
		return 0
	}
	return s.udp.BytesSent()
}

// BytesReceived estimates the bytes received, IP and UDP headers included.
func (s *Session) BytesReceived() int64 {
	if s == nil || s.udp == nil {
		return 0
	}
	return s.udp.BytesReceived()
}

// Close ends the connection with the given application error code and
// releases the socket. It is safe on a nil or failed Session.
func (s *Session) Close(code uint64) {
	if s == nil {
		return
	}
	if s.Conn != nil {
		_ = s.Conn.CloseWithError(quicgo.ApplicationErrorCode(code), "")
	}
	if s.tr != nil {
		_ = s.tr.Close()
	}
	if s.udp != nil {
		_ = s.udp.Close()
	}
}

// Classify maps a quic-go error to an error class: timeouts, certificate
// problems, other TLS failures, everything else as quic_handshake.
func Classify(err error) protocol.ErrorClass {
	if err == nil {
		return protocol.ErrNone
	}
	if errors.Is(err, errRefused) {
		return protocol.ErrConnRefused
	}
	if netguard.IsBlocked(err) {
		return protocol.ErrBlockedByPolicy
	}
	if c, ok := modutil.ClassifyTLS(err); ok {
		return c
	}
	var handshakeTimeout *quicgo.HandshakeTimeoutError
	var idleTimeout *quicgo.IdleTimeoutError
	if errors.As(err, &handshakeTimeout) || errors.As(err, &idleTimeout) || modutil.IsTimeout(err) {
		return protocol.ErrTimeout
	}
	var te *quicgo.TransportError
	if errors.As(err, &te) {
		// 0x100..0x1ff are TLS alerts carried in CONNECTION_CLOSE.
		if te.ErrorCode >= 0x100 && te.ErrorCode <= 0x1ff {
			switch uint8(te.ErrorCode - 0x100) {
			case 45: // certificate_expired
				return protocol.ErrTLSCertExpired
			case 42, 43, 44, 46, 48: // bad, unsupported, revoked, unknown certificate, unknown CA
				return protocol.ErrTLSCertInvalid
			}
			return protocol.ErrTLSHandshake
		}
		return protocol.ErrQUICHandshake
	}
	if c := modutil.Classify(err, protocol.ErrNone); c != protocol.ErrNone {
		return c
	}
	return protocol.ErrQUICHandshake
}
