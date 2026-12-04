package main

import (
	"bytes"
	"net/netip"
	"testing"
)

func TestRespond(t *testing.T) {
	// Query for www.e2e-target.net, type A, class IN, RD set, ID 0x1234.
	query := []byte{0x12, 0x34, 0x01, 0x00, 0, 1, 0, 0, 0, 0, 0, 0}
	query = append(query, 3, 'w', 'w', 'w', 10, 'e', '2', 'e', '-', 't', 'a', 'r', 'g', 'e', 't', 3, 'n', 'e', 't', 0, 0, 1, 0, 1)
	answer := netip.MustParseAddr("203.0.113.10")

	tests := []struct {
		name      string
		q         []byte
		wantErr   bool
		wantCount byte
	}{
		{"a record", query, false, 1},
		{"aaaa has no record", append(append([]byte{}, query[:len(query)-4]...), 0, 28, 0, 1), false, 0},
		{"too short", query[:8], true, 0},
		{"response is not answered", append([]byte{0x12, 0x34, 0x81}, query[3:]...), true, 0},
		{"truncated question", query[:20], true, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, err := respond(tt.q, answer)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, want error %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if resp[0] != 0x12 || resp[1] != 0x34 || resp[2]&0x80 == 0 || resp[3]&0x0F != 0 {
				t.Errorf("header = % x", resp[:4])
			}
			if resp[7] != tt.wantCount {
				t.Errorf("answers = %d, want %d", resp[7], tt.wantCount)
			}
			if tt.wantCount == 1 && !bytes.HasSuffix(resp, []byte{203, 0, 113, 10}) {
				t.Errorf("answer does not end with the address: % x", resp)
			}
		})
	}
}
