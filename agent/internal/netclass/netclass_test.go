package netclass

import (
	"testing"
	"testing/fstest"
)

const routeHeader = "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n"

func route(iface, dest, flags, mask string) string {
	return iface + "\t" + dest + "\t0102A8C0\t" + flags + "\t0\t0\t100\t" + mask + "\t0\t0\t0\n"
}

func TestDetectFS(t *testing.T) {
	defaultV6 := "00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000000000000000001 00000400 00000001 00000000 00000003 "
	cases := []struct {
		name   string
		files  map[string]string
		known  bool
		mobile bool
	}{
		{
			name:  "wired ethernet",
			files: map[string]string{"proc/net/route": routeHeader + route("eth0", "00000000", "0003", "00000000") + route("eth0", "0002A8C0", "0001", "00FFFFFF")},
			known: true,
		},
		{
			name:   "modem by name",
			files:  map[string]string{"proc/net/route": routeHeader + route("wwan0", "00000000", "0003", "00000000")},
			known:  true,
			mobile: true,
		},
		{
			name: "modem by device type",
			files: map[string]string{
				"proc/net/route":             routeHeader + route("mbim0", "00000000", "0003", "00000000"),
				"sys/class/net/mbim0/uevent": "INTERFACE=mbim0\nIFINDEX=3\nDEVTYPE=wwan\n",
			},
			known: true, mobile: true,
		},
		{
			name: "phone over USB",
			files: map[string]string{
				"proc/net/route":                   routeHeader + route("usb0", "00000000", "0003", "00000000"),
				"sys/class/net/usb0/device/uevent": "DEVTYPE=usb_interface\nDRIVER=rndis_host\n",
			},
			known: true, mobile: true,
		},
		{
			name: "default route over IPv6 only, iPhone",
			files: map[string]string{
				"proc/net/route":                   routeHeader,
				"proc/net/ipv6_route":              defaultV6 + "eth1\n",
				"sys/class/net/eth1/device/uevent": "DRIVER=ipheth\n",
			},
			known: true, mobile: true,
		},
		{
			name: "one of two default routes is mobile",
			files: map[string]string{
				"proc/net/route": routeHeader + route("eth0", "00000000", "0003", "00000000") + route("wwp0s20u4", "00000000", "0003", "00000000"),
			},
			known: true, mobile: true,
		},
		{
			name:  "rejected default route does not count",
			files: map[string]string{"proc/net/route": routeHeader + route("wwan0", "00000000", "0201", "00000000")},
		},
		{
			name:  "no default route",
			files: map[string]string{"proc/net/route": routeHeader + route("eth0", "0002A8C0", "0001", "00FFFFFF")},
		},
		{
			name:  "no routing table",
			files: map[string]string{},
		},
		{
			name: "wifi with an unrelated driver",
			files: map[string]string{
				"proc/net/route":                    routeHeader + route("wlan0", "00000000", "0003", "00000000"),
				"sys/class/net/wlan0/uevent":        "DEVTYPE=wlan\n",
				"sys/class/net/wlan0/device/uevent": "DRIVER=iwlwifi\n",
			},
			known: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fsys := fstest.MapFS{}
			for name, body := range c.files {
				fsys[name] = &fstest.MapFile{Data: []byte(body)}
			}
			v := DetectFS(fsys)
			if v.Known != c.known || v.Mobile != c.mobile || v.Reason == "" {
				t.Fatalf("DetectFS = %+v, want known %v mobile %v", v, c.known, c.mobile)
			}
		})
	}
}

func TestDetectInContainerIsUnknown(t *testing.T) {
	if v := Detect(true); v.Known {
		t.Fatalf("Detect(container) = %+v, want unknown", v)
	}
}
