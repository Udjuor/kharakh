//go:build windows

package main

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

var (
	user32      = syscall.NewLazyDLL("user32.dll")
	kernel32    = syscall.NewLazyDLL("kernel32.dll")
	gdi32       = syscall.NewLazyDLL("gdi32.dll")
	shell32     = syscall.NewLazyDLL("shell32.dll")
	ole32       = syscall.NewLazyDLL("ole32.dll")
	advapi32    = syscall.NewLazyDLL("advapi32.dll")
	comctl32    = syscall.NewLazyDLL("comctl32.dll")
	mfplat      = syscall.NewLazyDLL("mfplat.dll")
	mfdll       = syscall.NewLazyDLL("mf.dll")
	mfreadwrite = syscall.NewLazyDLL("mfreadwrite.dll")

	pMessageBoxW        = user32.NewProc("MessageBoxW")
	pShellExecuteW      = shell32.NewProc("ShellExecuteW")
	pIsUserAnAdmin      = shell32.NewProc("IsUserAnAdmin")
	pSHGetKnownFolder   = shell32.NewProc("SHGetKnownFolderPath")
	pCoInitializeEx     = ole32.NewProc("CoInitializeEx")
	pCoUninitialize     = ole32.NewProc("CoUninitialize")
	pCoCreateInstance   = ole32.NewProc("CoCreateInstance")
	pCoTaskMemFree      = ole32.NewProc("CoTaskMemFree")
	pRegCreateKeyExW    = advapi32.NewProc("RegCreateKeyExW")
	pRegSetValueExW     = advapi32.NewProc("RegSetValueExW")
	pRegCloseKey        = advapi32.NewProc("RegCloseKey")
	pRegDeleteTreeW     = advapi32.NewProc("RegDeleteTreeW")
	pRegDeleteKeyW      = advapi32.NewProc("RegDeleteKeyW")
	pGetModuleHandleW   = kernel32.NewProc("GetModuleHandleW")
	pInitCommonControls = comctl32.NewProc("InitCommonControlsEx")
)

type GUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

// guid("c60ac5fe-252a-478f-a0ef-bc8fa5f7cad3")
func guid(s string) GUID {
	s = strings.Trim(s, "{}")
	h := func(t string) uint64 {
		var v uint64
		for _, c := range t {
			v <<= 4
			switch {
			case c >= '0' && c <= '9':
				v |= uint64(c - '0')
			case c >= 'a' && c <= 'f':
				v |= uint64(c-'a') + 10
			case c >= 'A' && c <= 'F':
				v |= uint64(c-'A') + 10
			}
		}
		return v
	}
	p := strings.Split(s, "-")
	g := GUID{Data1: uint32(h(p[0])), Data2: uint16(h(p[1])), Data3: uint16(h(p[2]))}
	rest := p[3] + p[4]
	for i := 0; i < 8; i++ {
		g.Data4[i] = byte(h(rest[i*2 : i*2+2]))
	}
	return g
}

// comCall вызывает метод COM-объекта по номеру в таблице виртуальных функций.
//
//go:uintptrescapes
func comCall(obj uintptr, idx int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(idx)*unsafe.Sizeof(uintptr(0))))
	a := append([]uintptr{obj}, args...)
	r, _, _ := syscall.SyscallN(fn, a...)
	return r
}

func release(obj uintptr) {
	if obj != 0 {
		comCall(obj, 2)
	}
}

func failed(hr uintptr) bool { return int32(uint32(hr)) < 0 }

func u16(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func wstrAt(p uintptr) string {
	if p == 0 {
		return ""
	}
	var buf []uint16
	for i := uintptr(0); ; i += 2 {
		c := *(*uint16)(unsafe.Pointer(p + i))
		if c == 0 {
			break
		}
		buf = append(buf, c)
	}
	return syscall.UTF16ToString(buf)
}

const (
	MB_OK          = 0x0
	MB_YESNO       = 0x4
	MB_ICONERROR   = 0x10
	MB_ICONQUEST   = 0x20
	MB_ICONWARNING = 0x30
	MB_ICONINFO    = 0x40
	IDYES          = 6
)

func msgBox(owner uintptr, text, title string, flags uint32) int {
	r, _, _ := pMessageBoxW.Call(owner, uintptr(unsafe.Pointer(u16(text))), uintptr(unsafe.Pointer(u16(title))), uintptr(flags))
	return int(r)
}

func isAdmin() bool {
	r, _, _ := pIsUserAnAdmin.Call()
	return r != 0
}

func shellExec(verb, file, params string) bool {
	var v uintptr
	if verb != "" {
		v = uintptr(unsafe.Pointer(u16(verb)))
	}
	var p uintptr
	if params != "" {
		p = uintptr(unsafe.Pointer(u16(params)))
	}
	r, _, _ := pShellExecuteW.Call(0, v, uintptr(unsafe.Pointer(u16(file))), p, 0, 1)
	return r > 32
}

func openPath(path string) { shellExec("open", path, "") }

// relaunchElevated перезапускает программу с правами администратора (окно UAC).
func relaunchElevated(args []string) {
	exe, _ := os.Executable()
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = syscall.EscapeArg(a)
	}
	shellExec("runas", exe, strings.Join(q, " "))
}

var (
	FOLDERID_Desktop        = guid("B4BFCC3A-DB2C-424C-B029-7FE99A87C641")
	FOLDERID_Pictures       = guid("33E28130-4E1E-4676-835A-98395C3BC3BB")
	FOLDERID_CommonPrograms = guid("0139D44E-6AFE-49F2-8690-3DAFCAE6FFB8")
)

func knownFolder(id *GUID) string {
	var p uintptr
	r, _, _ := pSHGetKnownFolder.Call(uintptr(unsafe.Pointer(id)), 0, 0, uintptr(unsafe.Pointer(&p)))
	if failed(r) {
		return ""
	}
	s := wstrAt(p)
	pCoTaskMemFree.Call(p)
	return s
}

// runHidden запускает системную утилиту без окна консоли.
func runHidden(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func sys32(exe string) string {
	return os.Getenv("SystemRoot") + `\System32\` + exe
}

// ---------- реестр ----------

const (
	HKEY_LOCAL_MACHINE = 0x80000002
	KEY_ALL_ACCESS     = 0xF003F
	KEY_WOW64_64KEY    = 0x0100
	REG_SZ             = 1
	REG_DWORD          = 4
)

func regWrite(subkey string, values map[string]interface{}) error {
	var hk uintptr
	r, _, _ := pRegCreateKeyExW.Call(HKEY_LOCAL_MACHINE, uintptr(unsafe.Pointer(u16(subkey))), 0, 0, 0,
		KEY_ALL_ACCESS|KEY_WOW64_64KEY, 0, uintptr(unsafe.Pointer(&hk)), 0)
	if r != 0 {
		return syscall.Errno(r)
	}
	defer pRegCloseKey.Call(hk)
	for name, v := range values {
		switch x := v.(type) {
		case string:
			w, _ := syscall.UTF16FromString(x)
			pRegSetValueExW.Call(hk, uintptr(unsafe.Pointer(u16(name))), 0, REG_SZ,
				uintptr(unsafe.Pointer(&w[0])), uintptr(len(w)*2))
			runtime.KeepAlive(w)
		case uint32:
			d := x
			pRegSetValueExW.Call(hk, uintptr(unsafe.Pointer(u16(name))), 0, REG_DWORD,
				uintptr(unsafe.Pointer(&d)), 4)
		}
	}
	return nil
}

func regDelete(subkey string) {
	pRegDeleteTreeW.Call(HKEY_LOCAL_MACHINE, uintptr(unsafe.Pointer(u16(subkey))))
	pRegDeleteKeyW.Call(HKEY_LOCAL_MACHINE, uintptr(unsafe.Pointer(u16(subkey))))
}

// ---------- ярлык .lnk ----------

var (
	CLSID_ShellLink  = guid("00021401-0000-0000-C000-000000000046")
	IID_IShellLinkW  = guid("000214F9-0000-0000-C000-000000000046")
	IID_IPersistFile = guid("0000010b-0000-0000-C000-000000000046")
)

// createShortcut — вызывать в потоке с инициализированным COM.
func createShortcut(lnkPath, target, args, desc string) error {
	var sl uintptr
	r, _, _ := pCoCreateInstance.Call(uintptr(unsafe.Pointer(&CLSID_ShellLink)), 0, 1,
		uintptr(unsafe.Pointer(&IID_IShellLinkW)), uintptr(unsafe.Pointer(&sl)))
	if failed(r) {
		return syscall.Errno(r)
	}
	defer release(sl)
	comCall(sl, 20, uintptr(unsafe.Pointer(u16(target)))) // SetPath
	if args != "" {
		comCall(sl, 11, uintptr(unsafe.Pointer(u16(args)))) // SetArguments
	}
	comCall(sl, 7, uintptr(unsafe.Pointer(u16(desc)))) // SetDescription
	comCall(sl, 9, uintptr(unsafe.Pointer(u16(dirOf(target)))))
	comCall(sl, 17, uintptr(unsafe.Pointer(u16(target))), 0) // SetIconLocation
	var pf uintptr
	if failed(comCall(sl, 0, uintptr(unsafe.Pointer(&IID_IPersistFile)), uintptr(unsafe.Pointer(&pf)))) {
		return syscall.EINVAL
	}
	defer release(pf)
	if hr := comCall(pf, 6, uintptr(unsafe.Pointer(u16(lnkPath))), 1); failed(hr) {
		return syscall.Errno(hr)
	}
	return nil
}

func dirOf(p string) string {
	i := strings.LastIndex(p, `\`)
	if i < 0 {
		return p
	}
	return p[:i]
}

const (
	COINIT_MULTITHREADED     = 0x0
	COINIT_APARTMENTTHREADED = 0x2
)

// withCOM выполняет f в отдельном потоке ОС с инициализированным COM и ждёт результата.
func withCOM(model uintptr, f func()) {
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		pCoInitializeEx.Call(0, model)
		defer pCoUninitialize.Call()
		f()
		close(done)
	}()
	<-done
}
