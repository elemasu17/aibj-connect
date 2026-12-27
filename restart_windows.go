package main

import (
	"encoding/xml"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func askDesktopRestart(question string) (bool, error) {
	const idYes = 6
	answer, err := windows.MessageBox(0, windows.StringToUTF16Ptr(question), windows.StringToUTF16Ptr("AIBJ Connect"),
		windows.MB_YESNO|windows.MB_DEFBUTTON2|windows.MB_ICONWARNING|windows.MB_SETFOREGROUND)
	return answer == idYes, err
}

type windowsDesktop struct {
	exe, appID string
	session    uint32
	user       *windows.SID
}

// Resolve the executable and activation ID from the same registered, Store-signed
// package. A standalone codex.exe (including the bundled CLI) must not be stopped.
func installedDesktop() (windowsDesktop, error) {
	return installedPackage(storeFamily, true)
}

func installedPackage(family string, storeOnly bool) (windowsDesktop, error) {
	name, err := storePackage(family, storeOnly)
	if err != nil {
		return windowsDesktop{}, err
	}
	if name == "" {
		return windowsDesktop{}, errDesktopMissing
	}
	path := make([]uint16, 32768)
	size := uint32(len(path))
	status, _, _ := systemKernel.NewProc("GetPackagePathByFullName").Call(
		uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(name))), uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&path[0])))
	if status != 0 {
		return windowsDesktop{}, fmt.Errorf("读取应用安装位置失败：%d", status)
	}
	return desktopFromManifest(windows.UTF16ToString(path), family)
}

func desktopFromManifest(dir, family string) (windowsDesktop, error) {
	data, _, err := readOptional(filepath.Join(dir, "AppxManifest.xml"))
	if err != nil {
		return windowsDesktop{}, err
	}
	var pkg struct {
		Apps []struct {
			ID  string `xml:"Id,attr"`
			Exe string `xml:"Executable,attr"`
		} `xml:"Applications>Application"`
	}
	if xml.Unmarshal(data, &pkg) != nil || len(pkg.Apps) == 0 || pkg.Apps[0].ID == "" || !filepath.IsLocal(pkg.Apps[0].Exe) {
		return windowsDesktop{}, errors.New("无法识别安装清单中的应用")
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return windowsDesktop{}, err
	}
	app := windowsDesktop{exe: filepath.Join(dir, pkg.Apps[0].Exe), appID: family + "!" + pkg.Apps[0].ID, user: user.User.Sid}
	err = windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &app.session)
	return app, err
}

func (app windowsDesktop) matches(h windows.Handle) (bool, error) {
	path := make([]uint16, 32768)
	size := uint32(len(path))
	if err := windows.QueryFullProcessImageName(h, 0, &path[0], &size); err != nil {
		return false, err
	}
	if !strings.EqualFold(windows.UTF16ToString(path[:size]), app.exe) {
		return false, nil
	}
	var token windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &token); err != nil {
		return false, err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return false, err
	}
	return user.User.Sid.Equals(app.user), nil
}

func (app windowsDesktop) processes(stop bool) (bool, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(snapshot)
	access := uint32(windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.SYNCHRONIZE)
	if stop {
		access |= windows.PROCESS_TERMINATE
	}
	var targets []windows.Handle
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if !strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), filepath.Base(app.exe)) {
			continue
		}
		var session uint32
		if windows.ProcessIdToSessionId(entry.ProcessID, &session) != nil || session != app.session {
			continue
		}
		h, err := windows.OpenProcess(access, false, entry.ProcessID)
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) { // exited after the snapshot
			continue
		}
		if err != nil {
			return false, err
		}
		defer windows.CloseHandle(h)
		ok, err := app.matches(h)
		if status, waitErr := windows.WaitForSingleObject(h, 0); waitErr != nil {
			return false, waitErr
		} else if status == windows.WAIT_OBJECT_0 {
			continue
		}
		if err != nil {
			return false, err
		}
		if ok {
			if !stop {
				return true, nil
			}
			targets = append(targets, h)
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return false, err
	}
	// Collect verified handles first. Stopping the main process may also
	// terminate its children, so a signaled handle counts as a successful exit.
	for _, h := range targets {
		terminateErr := windows.TerminateProcess(h, 1)
		status, err := windows.WaitForSingleObject(h, 5000)
		if err != nil {
			return false, err
		}
		if status != windows.WAIT_OBJECT_0 {
			if terminateErr != nil {
				return false, terminateErr
			}
			return false, errors.New("等待应用退出超时")
		}
	}
	return len(targets) != 0, nil
}

func restartDesktop() error {
	app, err := installedDesktop()
	if err != nil {
		return err
	}
	return app.relaunch()
}

func (app windowsDesktop) relaunch() error {
	dir, err := windows.GetWindowsDirectory()
	if err != nil {
		return err
	}
	explorer := windows.StringToUTF16Ptr(filepath.Join(dir, "explorer.exe"))
	target := windows.StringToUTF16Ptr(`shell:AppsFolder\` + app.appID)
	return app.restart(func() error {
		return windows.ShellExecute(0, nil, explorer, target, nil, windows.SW_SHOWNORMAL)
	})
}

func (app windowsDesktop) restart(launch func() error) error {
	if _, err := app.processes(true); err != nil {
		return err
	}
	if err := launch(); err != nil {
		return err
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		time.Sleep(250 * time.Millisecond)
		if running, err := app.processes(false); err != nil || running {
			return err
		}
	}
	return errors.New("未检测到应用启动")
}
