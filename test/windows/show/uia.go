//go:build windows

package main

import (
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// What a screen reader does, through UI Automation. The numbers are places in the tables of
// UIAutomationClient.h, the same as in internal/engine/adapter/windows.

const (
	elementFromHandle = 6
	elementFromPoint  = 7
	trueCondition     = 21
	setAutoFocus      = 59
	findAll           = 6
	getPattern        = 16
	controlType       = 21
	currentName       = 23
	isEnabled         = 28
	boundingRect      = 43
	arrayLength       = 3
	arrayElement      = 4
	descendants       = 4
	invokePattern     = 10000
	invokeInvoke      = 3
)

type uia struct{ p unsafe.Pointer }

type element struct {
	kind int32
	name string
	on   bool
	at   rect
}

// method calls a method of a COM object.
//
//go:uintptrescapes
func method(obj unsafe.Pointer, slot int, args ...uintptr) uintptr {
	table := *(*unsafe.Pointer)(obj)
	fn := *(*uintptr)(unsafe.Add(table, uintptr(slot)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(obj)}, args...)...)
	return r
}

func release(obj unsafe.Pointer) {
	if obj != nil {
		method(obj, 2)
	}
}

func newUIA() *uia {
	ole := windows.NewLazySystemDLL("ole32.dll")
	ole.NewProc("CoInitializeEx").Call(0, 0)
	class := windows.GUID{Data1: 0xE22AD333, Data2: 0xB25F, Data3: 0x460C, Data4: [8]byte{0x83, 0xD0, 0x05, 0x81, 0x10, 0x73, 0x95, 0xC9}}
	iid := windows.GUID{Data1: 0x34723AFF, Data2: 0x0C9D, Data3: 0x49D0, Data4: [8]byte{0x98, 0x96, 0x7A, 0xB5, 0x2D, 0xF8, 0xCD, 0x8A}}
	u := new(uia)
	hr, _, _ := ole.NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&class)), 0, 1, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&u.p)))
	if u.p == nil {
		panic(stop(fmt.Sprintf("UI Automation: %#x", hr)))
	}
	method(u.p, setAutoFocus, 0)
	return u
}

func read(el unsafe.Pointer) element {
	e, on, name := new(element), new(int32), new(*uint16)
	method(el, controlType, uintptr(unsafe.Pointer(&e.kind)))
	method(el, isEnabled, uintptr(unsafe.Pointer(on)))
	method(el, boundingRect, uintptr(unsafe.Pointer(&e.at)))
	method(el, currentName, uintptr(unsafe.Pointer(name)))
	e.on = *on != 0
	if *name != nil {
		e.name = windows.UTF16PtrToString(*name)
		windows.NewLazySystemDLL("oleaut32.dll").NewProc("SysFreeString").Call(uintptr(unsafe.Pointer(*name)))
	}
	return *e
}

// each calls f for everything in a window.
func (u *uia) each(window uintptr, f func(unsafe.Pointer)) {
	root, cond, all, n := new(unsafe.Pointer), new(unsafe.Pointer), new(unsafe.Pointer), new(int32)
	method(u.p, elementFromHandle, window, uintptr(unsafe.Pointer(root)))
	method(u.p, trueCondition, uintptr(unsafe.Pointer(cond)))
	if *root == nil || *cond == nil {
		return
	}
	defer release(*root)
	defer release(*cond)
	method(*root, findAll, descendants, uintptr(*cond), uintptr(unsafe.Pointer(all)))
	if *all == nil {
		return
	}
	defer release(*all)
	method(*all, arrayLength, uintptr(unsafe.Pointer(n)))
	for i := range *n {
		el := new(unsafe.Pointer)
		if method(*all, arrayElement, uintptr(i), uintptr(unsafe.Pointer(el))); *el != nil {
			f(*el)
			release(*el)
		}
	}
}

func (u *uia) buttons(window uintptr) (out []element) {
	u.each(window, func(el unsafe.Pointer) { out = append(out, read(el)) })
	return out
}

func find(els []element, name string) *element {
	for i := range els {
		if els[i].name == name {
			return &els[i]
		}
	}
	return nil
}

// at is the name of what is at a point of the screen.
func (u *uia) at(x, y int32) string {
	el := new(unsafe.Pointer)
	method(u.p, elementFromPoint, uintptr(uint32(x))|uintptr(uint32(y))<<32, uintptr(unsafe.Pointer(el)))
	if *el == nil {
		return ""
	}
	defer release(*el)
	return read(*el).name
}

func (u *uia) invoke(window uintptr, name string) {
	u.each(window, func(el unsafe.Pointer) {
		if read(el).name != name {
			return
		}
		p := new(unsafe.Pointer)
		method(el, getPattern, invokePattern, uintptr(unsafe.Pointer(p)))
		if check(*p != nil, "the button can be invoked") {
			method(*p, invokeInvoke)
			release(*p)
		}
	})
}
