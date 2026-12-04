//go:build windows

package netclass

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Detect classifies the link of the host from the adapter of the default
// route and the connection cost of the Network List Manager. Both are read
// without privileges; no packet leaves the host.
func Detect(inContainer bool) Verdict {
	if inContainer {
		return Unknown("running in a container")
	}
	adapter, adapterErr := defaultAdapter()
	cost, costErr := connectionCost()
	return ClassifyWindows(adapter, adapterErr, cost, costErr)
}

// probeAddr is a documentation address (RFC 5737). Asking for the best
// interface towards it is a lookup in the routing table and selects the
// default route.
var probeAddr = [4]byte{192, 0, 2, 1}

func defaultAdapter() (Adapter, error) {
	var index uint32
	if err := windows.GetBestInterfaceEx(&windows.SockaddrInet4{Addr: probeAddr}, &index); err != nil {
		return Adapter{}, fmt.Errorf("best interface: %w", err)
	}
	size := uint32(16 << 10)
	for range 3 {
		buf := make([]byte, size)
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, windows.GAA_FLAG_SKIP_ANYCAST|windows.GAA_FLAG_SKIP_MULTICAST|windows.GAA_FLAG_SKIP_DNS_SERVER, 0, first, &size)
		if errors.Is(err, windows.ERROR_BUFFER_OVERFLOW) {
			continue
		}
		if err != nil {
			return Adapter{}, fmt.Errorf("adapters: %w", err)
		}
		for a := first; a != nil; a = a.Next {
			if a.IfIndex == index {
				return Adapter{Type: a.IfType, Description: windows.UTF16PtrToString(a.Description)}, nil
			}
		}
		return Adapter{}, fmt.Errorf("interface %d not found", index)
	}
	return Adapter{}, errors.New("adapter list keeps growing")
}

var (
	ole32                = windows.NewLazySystemDLL("ole32.dll")
	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")

	clsidNetworkListManager = windows.GUID{Data1: 0xDCB00C01, Data2: 0x570F, Data3: 0x4A9B, Data4: [8]byte{0x8D, 0x69, 0x19, 0x9F, 0xDB, 0xA5, 0x72, 0x3B}}
	iidNetworkCostManager   = windows.GUID{Data1: 0xDCB00008, Data2: 0x570F, Data3: 0x4A9B, Data4: [8]byte{0x8D, 0x69, 0x19, 0x9F, 0xDB, 0xA5, 0x72, 0x3B}}
)

const (
	coinitMultithreaded = 0x0
	clsctxAll           = 0x17
	rpcEChangedMode     = 0x80010106
)

// connectionCost asks INetworkCostManager::GetCost for the cost of the
// machine's connection to the Internet.
func connectionCost() (uint32, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := procCoInitializeEx.Call(0, coinitMultithreaded)
	switch uint32(hr) {
	case 0, 1: // S_OK, S_FALSE: this call must be balanced
		defer procCoUninitialize.Call()
	case rpcEChangedMode:
	default:
		return 0, fmt.Errorf("CoInitializeEx: 0x%x", uint32(hr))
	}
	var obj unsafe.Pointer
	hr, _, _ = procCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidNetworkListManager)), 0, clsctxAll,
		uintptr(unsafe.Pointer(&iidNetworkCostManager)), uintptr(unsafe.Pointer(&obj)))
	if hr != 0 || obj == nil {
		return 0, fmt.Errorf("CoCreateInstance: 0x%x", uint32(hr))
	}
	// INetworkCostManager: IUnknown (QueryInterface, AddRef, Release), then
	// GetCost, GetDataPlanStatus, SetDestinationAddresses.
	vtbl := *(**[4]uintptr)(obj)
	defer syscall.SyscallN(vtbl[2], uintptr(obj))
	var cost uint32
	hr, _, _ = syscall.SyscallN(vtbl[3], uintptr(obj), uintptr(unsafe.Pointer(&cost)), 0)
	if hr != 0 {
		return 0, fmt.Errorf("GetCost: 0x%x", uint32(hr))
	}
	return cost, nil
}
