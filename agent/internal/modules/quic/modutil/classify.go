package modutil

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"os"

	"github.com/tjorvenhu/netpulse/agent/internal/netguard"
	"github.com/tjorvenhu/netpulse/protocol"
)

// Classify maps an error of a network operation to an error class. fallback
// is returned when nothing more specific is known.
func Classify(err error, fallback protocol.ErrorClass) protocol.ErrorClass {
	if err == nil {
		return protocol.ErrNone
	}
	if netguard.IsBlocked(err) {
		return protocol.ErrBlockedByPolicy
	}
	if errors.Is(err, netguard.ErrNoAddress) {
		return protocol.ErrNoAddress
	}
	if c, ok := ClassifyTLS(err); ok {
		return c
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		switch {
		case dnsErr.IsNotFound:
			return protocol.ErrDNSNXDomain
		case dnsErr.IsTimeout:
			return protocol.ErrDNSTimeout
		default:
			return protocol.ErrDNSOther
		}
	}
	if c := classifyErrno(err); c != protocol.ErrNone {
		return c
	}
	if IsTimeout(err) {
		return protocol.ErrTimeout
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return protocol.ErrConnReset
	}
	return fallback
}

// IsTimeout reports whether err is a deadline or timeout.
func IsTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// ClassifyTLS recognizes certificate and handshake errors of crypto/tls.
func ClassifyTLS(err error) (protocol.ErrorClass, bool) {
	var invalid x509.CertificateInvalidError
	if errors.As(err, &invalid) {
		if invalid.Reason == x509.Expired {
			return protocol.ErrTLSCertExpired, true
		}
		return protocol.ErrTLSCertInvalid, true
	}
	var hostname x509.HostnameError
	if errors.As(err, &hostname) {
		return protocol.ErrTLSHostname, true
	}
	var unknown x509.UnknownAuthorityError
	if errors.As(err, &unknown) {
		return protocol.ErrTLSCertInvalid, true
	}
	var verify *tls.CertificateVerificationError
	if errors.As(err, &verify) {
		return protocol.ErrTLSCertInvalid, true
	}
	var alert tls.AlertError
	if errors.As(err, &alert) {
		return protocol.ErrTLSHandshake, true
	}
	var header tls.RecordHeaderError
	if errors.As(err, &header) {
		return protocol.ErrTLSHandshake, true
	}
	return protocol.ErrNone, false
}
