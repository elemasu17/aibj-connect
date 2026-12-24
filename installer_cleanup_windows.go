package main

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func askInstallerCleanup(question string, wait time.Duration) bool {
	box := windows.NewLazySystemDLL("user32.dll").NewProc("MessageBoxTimeoutW")
	if box.Find() != nil {
		return false
	}
	const idYes = 6
	answer, _, _ := box.Call(0,
		uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(question))),
		uintptr(unsafe.Pointer(windows.StringToUTF16Ptr("AIBJ Codex Connect"))),
		windows.MB_YESNOCANCEL|windows.MB_DEFBUTTON2|windows.MB_ICONQUESTION|windows.MB_SETFOREGROUND,
		0, uintptr(wait.Milliseconds()))
	return answer == idYes
}
