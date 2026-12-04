package netclass

import (
	"errors"
	"strings"
	"testing"
)

func TestClassifyWindows(t *testing.T) {
	fail := errors.New("unavailable")
	wifi := Adapter{Type: 71, Description: "Intel(R) Wi-Fi 6E AX211"}
	tests := []struct {
		name       string
		adapter    Adapter
		adapterErr error
		cost       uint32
		costErr    error
		known      bool
		mobile     bool
		reason     string
	}{
		{name: "wired, unrestricted", adapter: Adapter{Type: 6, Description: "Realtek PCIe GbE"}, cost: CostUnrestricted, known: true, reason: "unmetered"},
		{name: "wifi marked metered", adapter: wifi, cost: CostFixed, known: true, mobile: true, reason: "metered"},
		{name: "variable cost with roaming", adapter: wifi, cost: CostVariable | CostRoaming, known: true, mobile: true, reason: "metered"},
		{name: "unrestricted but over limit", adapter: wifi, cost: CostUnrestricted | CostOverDataLimit, known: true, mobile: true, reason: "metered"},
		{name: "congested only", adapter: wifi, cost: CostUnrestricted | CostCongested, known: true, reason: "unmetered"},
		{name: "mobile broadband adapter", adapter: Adapter{Type: ifTypeWWANPP2, Description: "Generic Mobile Broadband Adapter"}, cost: CostUnrestricted, known: true, mobile: true, reason: "mobile broadband"},
		{name: "mobile broadband without cost", adapter: Adapter{Type: ifTypeWWANPP}, costErr: fail, known: true, mobile: true, reason: "mobile broadband"},
		{name: "android usb tethering", adapter: Adapter{Type: 6, Description: "Remote NDIS based Internet Sharing Device"}, cost: CostUnrestricted, known: true, mobile: true, reason: "USB tethering"},
		{name: "iphone usb tethering", adapter: Adapter{Type: 6, Description: "Apple Mobile Device Ethernet #2"}, cost: CostUnrestricted, known: true, mobile: true, reason: "USB tethering"},
		{name: "ppp", adapter: Adapter{Type: ifTypePPP}, cost: CostUnrestricted, known: true, mobile: true, reason: "point-to-point"},
		{name: "no cost", adapter: wifi, costErr: fail, reason: "unavailable"},
		{name: "unknown cost", adapter: wifi, cost: 0, reason: "no connection cost"},
		{name: "adapter unreadable, unrestricted", adapterErr: fail, cost: CostUnrestricted, known: true, reason: "unmetered"},
		{name: "adapter unreadable, metered", adapterErr: fail, cost: CostVariable, known: true, mobile: true, reason: "metered"},
		{name: "nothing readable", adapterErr: fail, costErr: fail, reason: "unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := ClassifyWindows(tt.adapter, tt.adapterErr, tt.cost, tt.costErr)
			if v.Known != tt.known || v.Mobile != tt.mobile || !strings.Contains(v.Reason, tt.reason) {
				t.Errorf("got %+v, want known %v mobile %v reason containing %q", v, tt.known, tt.mobile, tt.reason)
			}
		})
	}
}
