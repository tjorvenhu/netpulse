// Command target is the measurement target of the end-to-end test. It answers
// HTTP on :80 and DNS over UDP and TCP on :53, and nothing else. Ping needs no
// code: the kernel of the container answers echo requests.
//
// The same binary has two more roles for the scenarios, selected by E2E_MODE:
// "mitm" (mitm.go) sits between one agent and the controller and can forge
// answers, "hooks" (hooks.go) receives webhooks of the notification engine.
// "target ctl METHOD URL" talks to the control port of either from inside the
// container (the image has no shell and no HTTP client).
//
// The DNS side is deliberately tiny: every query of class IN gets an
// authoritative NOERROR answer, with one A record (E2E_DNS_ANSWER) for type A
// and no records for other types. That is enough for the agent's dns module,
// which judges by the response code.
package main

import (
	"encoding/binary"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"time"
)

func main() {
	if len(os.Args) == 4 && os.Args[1] == "ctl" {
		os.Exit(ctl(os.Args[2], os.Args[3]))
	}
	switch os.Getenv("E2E_MODE") {
	case "mitm":
		runMITM()
		return
	case "hooks":
		runHooks()
		return
	}
	answer, err := netip.ParseAddr(envOr("E2E_DNS_ANSWER", "203.0.113.10"))
	if err != nil || !answer.Is4() {
		log.Fatalf("E2E_DNS_ANSWER must be an IPv4 address")
	}
	name := envOr("E2E_TARGET_NAME", "target")

	go serveDNSUDP(answer)
	go serveDNSTCP(answer)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "netpulse e2e "+name+"\n")
	})
	srv := &http.Server{Addr: ":80", Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	log.Printf("target %s: http :80, dns :53 (answer %s)", name, answer)
	log.Fatal(srv.ListenAndServe())
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func serveDNSUDP(answer netip.Addr) {
	pc, err := net.ListenPacket("udp", ":53")
	if err != nil {
		log.Fatalf("dns udp: %v", err)
	}
	buf := make([]byte, 4096)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			log.Printf("dns udp read: %v", err)
			continue
		}
		if resp, err := respond(buf[:n], answer); err == nil {
			_, _ = pc.WriteTo(resp, from)
		}
	}
}

func serveDNSTCP(answer netip.Addr) {
	ln, err := net.Listen("tcp", ":53")
	if err != nil {
		log.Fatalf("dns tcp: %v", err)
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			log.Printf("dns tcp accept: %v", err)
			continue
		}
		go func(c net.Conn) {
			defer c.Close()
			for {
				_ = c.SetDeadline(time.Now().Add(10 * time.Second))
				var l [2]byte
				if _, err := io.ReadFull(c, l[:]); err != nil {
					return
				}
				msg := make([]byte, binary.BigEndian.Uint16(l[:]))
				if _, err := io.ReadFull(c, msg); err != nil {
					return
				}
				resp, err := respond(msg, answer)
				if err != nil {
					return
				}
				out := binary.BigEndian.AppendUint16(nil, uint16(len(resp)))
				if _, err := c.Write(append(out, resp...)); err != nil {
					return
				}
			}
		}(c)
	}
}

var errMalformed = errors.New("malformed query")

// respond builds the answer to one query: header, the question as asked and,
// for type A, one record that points back at the question name.
func respond(q []byte, answer netip.Addr) ([]byte, error) {
	if len(q) < 12 || binary.BigEndian.Uint16(q[4:6]) != 1 || q[2]&0x80 != 0 {
		return nil, errMalformed
	}
	// The question: labels up to the root label, then type and class.
	i := 12
	for {
		if i >= len(q) {
			return nil, errMalformed
		}
		l := int(q[i])
		if l == 0 {
			i++
			break
		}
		if l&0xC0 != 0 {
			return nil, errMalformed
		}
		i += 1 + l
	}
	if i+4 > len(q) {
		return nil, errMalformed
	}
	question := q[12 : i+4]
	qtype := binary.BigEndian.Uint16(q[i : i+2])
	qclass := binary.BigEndian.Uint16(q[i+2 : i+4])

	resp := make([]byte, 12, 12+len(question)+16)
	copy(resp[0:2], q[0:2])        // ID
	resp[2] = 0x84 | (q[2] & 0x01) // QR, AA, RD as asked
	resp[3] = 0x80                 // RA, NOERROR
	binary.BigEndian.PutUint16(resp[4:6], 1)
	resp = append(resp, question...)
	if qtype == 1 && qclass == 1 {
		binary.BigEndian.PutUint16(resp[6:8], 1)
		a := answer.As4()
		resp = append(resp,
			0xC0, 0x0C, // name: pointer to the question
			0x00, 0x01, 0x00, 0x01, // A, IN
			0x00, 0x00, 0x00, 0x3C, // TTL 60
			0x00, 0x04, a[0], a[1], a[2], a[3])
	}
	return resp, nil
}
