package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	wintrust          = windows.NewLazySystemDLL("wintrust.dll")
	provDataFromState = wintrust.NewProc("WTHelperProvDataFromStateData")
	provSignerFromCh  = wintrust.NewProc("WTHelperGetProvSignerFromChain")
	provCertFromCh    = wintrust.NewProc("WTHelperGetProvCertFromChain")
	sendTimeout       = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")
)

const claudePublisher = "Anthropic, PBC"

// Matches the leading fields of CRYPT_PROVIDER_CERT on 64-bit Windows.
type providerCert struct {
	Size uint32
	Cert *windows.CertContext
}

// Require a valid Authenticode signature whose leaf certificate names Anthropic.
func verifyClaudeSignature(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	info := windows.WinTrustFileInfo{Size: uint32(unsafe.Sizeof(windows.WinTrustFileInfo{})), FilePath: name}
	data := windows.WinTrustData{
		Size:                            uint32(unsafe.Sizeof(windows.WinTrustData{})),
		UIChoice:                        windows.WTD_UI_NONE,
		RevocationChecks:                windows.WTD_REVOKE_NONE,
		UnionChoice:                     windows.WTD_CHOICE_FILE,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&info),
		StateAction:                     windows.WTD_STATEACTION_VERIFY,
	}
	err = windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	defer func() {
		data.StateAction = windows.WTD_STATEACTION_CLOSE
		_ = windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	}()
	if err != nil {
		return fmt.Errorf("Windows 数字签名校验失败：%w", err)
	}
	for _, p := range []*windows.LazyProc{provDataFromState, provSignerFromCh, provCertFromCh} {
		if err := p.Find(); err != nil {
			return err
		}
	}
	prov, _, _ := provDataFromState.Call(uintptr(data.StateData))
	signer, _, _ := provSignerFromCh.Call(prov, 0, 0, 0)
	if signer == 0 {
		return errors.New("无法读取 Claude Code 的签名者")
	}
	certPtr, _, _ := provCertFromCh.Call(signer, 0)
	if certPtr == 0 {
		return errors.New("无法读取 Claude Code 的签名证书")
	}
	// The structure belongs to the WinTrust state, which stays open until return.
	cert := *(**providerCert)(unsafe.Pointer(&certPtr))
	var buf [256]uint16
	windows.CertGetNameString(cert.Cert, windows.CERT_NAME_SIMPLE_DISPLAY_TYPE, 0, nil, &buf[0], uint32(len(buf)))
	if got := windows.UTF16ToString(buf[:]); got != claudePublisher {
		return fmt.Errorf("Claude Code 的签名者是 %q，不是 %s", got, claudePublisher)
	}
	return nil
}

// Anthropic's native installer keeps the executable at %USERPROFILE%\.local\bin.
// A running claude.exe can be renamed but not replaced, so move it aside first.
func placeClaude(tgz, launcher, version string) error {
	dir := filepath.Dir(launcher)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(dir, ".aibj-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	binary := filepath.Join(stage, "claude.exe")
	if err := extractClaude(tgz, binary, "claude.exe"); err != nil {
		return err
	}
	if err := verifyClaudeSignature(binary); err != nil {
		return err
	}
	if _, err := os.Lstat(launcher); err == nil {
		old := filepath.Join(stage, "claude.exe.previous")
		if err := os.Rename(launcher, old); err != nil {
			return fmt.Errorf("请先退出正在运行的 Claude Code：%w", err)
		}
		if err := os.Rename(binary, launcher); err != nil {
			_ = os.Rename(old, launcher)
			return err
		}
		// A running copy stays locked. Leave it for the next run to clean up.
		if os.Remove(old) != nil {
			_ = os.Rename(old, filepath.Join(dir, ".claude-"+version+".old"))
		}
		return nil
	}
	return os.Rename(binary, launcher)
}

func pathContains(list, dir string) bool {
	for _, entry := range filepath.SplitList(list) {
		expanded, err := registry.ExpandString(entry)
		if err != nil {
			expanded = entry
		}
		if strings.EqualFold(filepath.Clean(expanded), filepath.Clean(dir)) {
			return true
		}
	}
	return false
}

// Add the launcher directory to the user's PATH and notify Explorer so new
// terminals pick it up. The existing value type and entries are kept.
func ensureClaudePath(launcher string) {
	dir := filepath.Dir(launcher)
	key, err := registry.OpenKey(registry.CURRENT_USER, "Environment", registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		fmt.Fprintf(os.Stderr, "请把 %s 加入用户 PATH：%v\n", dir, err)
		return
	}
	defer key.Close()
	current, kind, err := key.GetStringValue("Path")
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		fmt.Fprintf(os.Stderr, "请把 %s 加入用户 PATH：%v\n", dir, err)
		return
	}
	if pathContains(current, dir) {
		return
	}
	value := dir
	if current != "" {
		value = strings.TrimRight(current, ";") + ";" + dir
	}
	if kind == registry.SZ {
		err = key.SetStringValue("Path", value)
	} else {
		err = key.SetExpandStringValue("Path", value)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "请把 %s 加入用户 PATH：%v\n", dir, err)
		return
	}
	env, _ := windows.UTF16PtrFromString("Environment")
	const hwndBroadcast, wmSettingChange, smtoAbortIfHung = 0xffff, 0x1a, 0x2
	var result uintptr
	sendTimeout.Call(hwndBroadcast, wmSettingChange, 0, uintptr(unsafe.Pointer(env)), smtoAbortIfHung, 5000, uintptr(unsafe.Pointer(&result)))
	fmt.Fprintln(os.Stderr, "已把 "+dir+" 加入用户 PATH，新开的终端窗口即可使用 claude。")
}
