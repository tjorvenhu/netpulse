package publicapi

import "testing"

func TestParseAnonRate(t *testing.T) {
	tests := []struct {
		raw     string
		want    int
		wantErr bool
	}{
		{"", DefaultAnonRatePerMin, false},
		{"  ", DefaultAnonRatePerMin, false},
		{"120", 120, false},
		{" 1000 ", 1000, false},
		{"10", 10, false},
		{"100000", 100_000, false},
		{"9", 0, true},
		{"100001", 0, true},
		{"0", 0, true},
		{"-5", 0, true},
		{"600/min", 0, true},
		{"1e3", 0, true},
	}
	for _, tt := range tests {
		got, err := ParseAnonRate(tt.raw)
		if (err != nil) != tt.wantErr {
			t.Errorf("ParseAnonRate(%q) error = %v, want error %v", tt.raw, err, tt.wantErr)
			continue
		}
		if got != tt.want {
			t.Errorf("ParseAnonRate(%q) = %d, want %d", tt.raw, got, tt.want)
		}
	}
}
