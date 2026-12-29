package events

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var procGlobalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

// ReadMemory asks GlobalMemoryStatusEx.
func ReadMemory() (Memory, error) {
	// MEMORYSTATUSEX
	var s struct {
		Length, MemoryLoad                                 uint32
		TotalPhys, AvailPhys, TotalPageFile, AvailPageFile uint64
		TotalVirtual, AvailVirtual, AvailExtendedVirtual   uint64
	}
	s.Length = uint32(unsafe.Sizeof(s))
	if r, _, err := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&s))); r == 0 {
		return Memory{}, err
	}
	return Memory{Total: s.TotalPhys, Available: s.AvailPhys}, nil
}
