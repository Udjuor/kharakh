//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	pRegisterClassExW     = user32.NewProc("RegisterClassExW")
	pCreateWindowExW      = user32.NewProc("CreateWindowExW")
	pDefWindowProcW       = user32.NewProc("DefWindowProcW")
	pGetMessageW          = user32.NewProc("GetMessageW")
	pTranslateMessage     = user32.NewProc("TranslateMessage")
	pDispatchMessageW     = user32.NewProc("DispatchMessageW")
	pIsDialogMessageW     = user32.NewProc("IsDialogMessageW")
	pPostQuitMessage      = user32.NewProc("PostQuitMessage")
	pPostMessageW         = user32.NewProc("PostMessageW")
	pSendMessageW         = user32.NewProc("SendMessageW")
	pShowWindow           = user32.NewProc("ShowWindow")
	pUpdateWindow         = user32.NewProc("UpdateWindow")
	pDestroyWindow        = user32.NewProc("DestroyWindow")
	pLoadCursorW          = user32.NewProc("LoadCursorW")
	pLoadImageW           = user32.NewProc("LoadImageW")
	pGetSystemMetrics     = user32.NewProc("GetSystemMetrics")
	pSetWindowTextW       = user32.NewProc("SetWindowTextW")
	pGetWindowTextW       = user32.NewProc("GetWindowTextW")
	pEnableWindow         = user32.NewProc("EnableWindow")
	pGetDpiForSystem      = user32.NewProc("GetDpiForSystem")
	pSetWindowPos         = user32.NewProc("SetWindowPos")
	pAdjustWindowRectEx   = user32.NewProc("AdjustWindowRectEx")
	pInvalidateRect       = user32.NewProc("InvalidateRect")
	pBeginPaint           = user32.NewProc("BeginPaint")
	pEndPaint             = user32.NewProc("EndPaint")
	pFillRect             = user32.NewProc("FillRect")
	pDrawIconEx           = user32.NewProc("DrawIconEx")
	pGetSysColor          = user32.NewProc("GetSysColor")
	pGetSysColorBrush     = user32.NewProc("GetSysColorBrush")
	pSetForegroundWindow  = user32.NewProc("SetForegroundWindow")
	pCreateFontW          = gdi32.NewProc("CreateFontW")
	pCreateSolidBrush     = gdi32.NewProc("CreateSolidBrush")
	pSelectObject         = gdi32.NewProc("SelectObject")
	pSetTextColor         = gdi32.NewProc("SetTextColor")
	pSetBkColor           = gdi32.NewProc("SetBkColor")
	pSetBkMode            = gdi32.NewProc("SetBkMode")
	pTextOutW             = gdi32.NewProc("TextOutW")
	pSHBrowseForFolderW   = shell32.NewProc("SHBrowseForFolderW")
	pSHGetPathFromIDListW = shell32.NewProc("SHGetPathFromIDListW")
)

const (
	WS_OVERLAPPED    = 0x00000000
	WS_CAPTION       = 0x00C00000
	WS_SYSMENU       = 0x00080000
	WS_MINIMIZEBOX   = 0x00020000
	WS_CHILD         = 0x40000000
	WS_VISIBLE       = 0x10000000
	WS_TABSTOP       = 0x00010000
	WS_VSCROLL       = 0x00200000
	WS_EX_CLIENTEDGE = 0x200

	BS_DEFPUSHBUTTON = 1
	BS_AUTOCHECKBOX  = 3
	BM_GETCHECK      = 0xF0
	BM_SETCHECK      = 0xF1
	CBS_DROPDOWNLIST = 3
	CB_ADDSTRING     = 0x143
	CB_GETCURSEL     = 0x147
	CB_RESETCONTENT  = 0x14B
	CB_SETCURSEL     = 0x14E
	ES_AUTOHSCROLL   = 0x80
	ES_READONLY      = 0x800

	WM_DESTROY        = 0x0002
	WM_PAINT          = 0x000F
	WM_CLOSE          = 0x0010
	WM_SETFONT        = 0x0030
	WM_COMMAND        = 0x0111
	WM_CTLCOLORSTATIC = 0x0138
	WM_APP            = 0x8000

	COLOR_WINDOW = 5
	SWP_NOMOVE   = 0x2
	SWP_NOZORDER = 0x4
)

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type msgT struct {
	Hwnd     uintptr
	Message  uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	X, Y     int32
	LPrivate uint32
}

type rectT struct{ L, T, R, B int32 }

type paintStruct struct {
	Hdc       uintptr
	Erase     int32
	Rc        rectT
	Restore   int32
	IncUpdate int32
	Reserved  [32]byte
}

type browseInfo struct {
	Owner       uintptr
	Root        uintptr
	DisplayName *uint16
	Title       *uint16
	Flags       uint32
	Fn          uintptr
	LParam      uintptr
	Image       int32
}

// ID элементов
const (
	idInstall = 100 + iota
	idCancel
	idOnUnlock
	idDesktop
	idEnabled
	idCamera
	idRefresh
	idTest
	idPrivacy
	idShots
	idFolder
	idChange
	idOpen
	idSave
	idClose
)

const (
	msgInstallDone = WM_APP + 1
	msgTestDone    = WM_APP + 2
)

var (
	hInst, mainWnd              uintptr
	fontN, fontTitle, fontSmall uintptr
	hIcon, headerBrush          uintptr
	dpi                         = 96
	controls                    []uintptr
	ctlByID                     = map[int]uintptr{}
	hStatus, hHint              uintptr
	headerSub                   string
	cams                        []Camera
	cfg                         Config

	asyncMu   sync.Mutex
	asyncErr  error
	asyncMsg  string
	asyncFile string
)

func s(v int) int { return v * dpi / 96 }

func sendMsg(h uintptr, m uint32, w, l uintptr) uintptr {
	r, _, _ := pSendMessageW.Call(h, uintptr(m), w, l)
	return r
}

func setText(h uintptr, t string) { pSetWindowTextW.Call(h, uintptr(unsafe.Pointer(u16(t)))) }

func getText(h uintptr) string {
	buf := make([]uint16, 1024)
	pGetWindowTextW.Call(h, uintptr(unsafe.Pointer(&buf[0])), 1024)
	return syscall.UTF16ToString(buf)
}

func checked(id int) bool { return sendMsg(ctlByID[id], BM_GETCHECK, 0, 0) == 1 }
func setCheck(id int, v bool) {
	var x uintptr
	if v {
		x = 1
	}
	sendMsg(ctlByID[id], BM_SETCHECK, x, 0)
}
func enable(id int, v bool) {
	var x uintptr
	if v {
		x = 1
	}
	pEnableWindow.Call(ctlByID[id], x)
}

func mkFont(pt, weight int) uintptr {
	h := -(pt * dpi / 72)
	r, _, _ := pCreateFontW.Call(uintptr(int32(h)), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0,
		uintptr(unsafe.Pointer(u16("Segoe UI"))))
	return r
}

func ctl(class, text string, style, ex uint32, x, y, w, h, id int) uintptr {
	r, _, _ := pCreateWindowExW.Call(uintptr(ex), uintptr(unsafe.Pointer(u16(class))), uintptr(unsafe.Pointer(u16(text))),
		uintptr(WS_CHILD|WS_VISIBLE|style), uintptr(s(x)), uintptr(s(y)), uintptr(s(w)), uintptr(s(h)),
		mainWnd, uintptr(id), hInst, 0)
	sendMsg(r, WM_SETFONT, fontN, 1)
	controls = append(controls, r)
	if id != 0 {
		ctlByID[id] = r
	}
	return r
}

func label(text string, x, y, w, h int) uintptr { return ctl("STATIC", text, 0, 0, x, y, w, h, 0) }
func button(text string, x, y, w, id int, def bool) uintptr {
	st := uint32(WS_TABSTOP)
	if def {
		st |= BS_DEFPUSHBUTTON
	}
	return ctl("BUTTON", text, st, 0, x, y, w, 28, id)
}
func checkbox(text string, x, y, w, id int, v bool) {
	ctl("BUTTON", text, WS_TABSTOP|BS_AUTOCHECKBOX, 0, x, y, w, 22, id)
	setCheck(id, v)
}

func clearPage() {
	for _, h := range controls {
		pDestroyWindow.Call(h)
	}
	controls = nil
	ctlByID = map[int]uintptr{}
	hStatus, hHint = 0, 0
}

func resizeClient(w, h int) {
	r := rectT{0, 0, int32(s(w)), int32(s(h))}
	pAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&r)), WS_OVERLAPPED|WS_CAPTION|WS_SYSMENU|WS_MINIMIZEBOX, 0, 0)
	pSetWindowPos.Call(mainWnd, 0, 0, 0, uintptr(r.R-r.L), uintptr(r.B-r.T), SWP_NOMOVE|SWP_NOZORDER)
	pInvalidateRect.Call(mainWnd, 0, 1)
}

const pageW = 560

// ---------- страница установки ----------

func buildInstallPage() {
	clearPage()
	headerSub = "Установка"
	y := 100
	label("Программа будет фотографировать того, кто вводит неверный ПИН-код\r\n"+
		"или пароль на экране блокировки. Снимает камера GoPro (режим веб-камеры)\r\n"+
		"или любая другая камера компьютера.", 24, y, 512, 54)
	y += 64
	label("Папка установки:  "+installDir(), 24, y, 512, 20)
	y += 32
	checkbox("Фотографировать также при каждой разблокировке (даже с верным ПИН)", 24, y, 512, idOnUnlock, false)
	y += 28
	checkbox("Создать ярлык на рабочем столе", 24, y, 512, idDesktop, true)
	y += 36
	if isInstalled() {
		label("Программа уже установлена — она будет обновлена, настройки сохранятся.", 24, y, 512, 20)
	}
	y += 30
	hStatus = label("", 24, y+4, 300, 20)
	button("Установить", 330, y, 100, idInstall, true)
	button("Отмена", 436, y, 100, idCancel, false)
	resizeClient(pageW, y+48)
}

func startInstall() {
	o := InstallOptions{OnUnlock: checked(idOnUnlock), Desktop: checked(idDesktop)}
	enable(idInstall, false)
	enable(idCancel, false)
	setText(hStatus, "Устанавливаю…")
	go func() {
		err := doInstall(o)
		asyncMu.Lock()
		asyncErr = err
		asyncMu.Unlock()
		pPostMessageW.Call(mainWnd, msgInstallDone, 0, 0)
	}()
}

// ---------- страница настроек ----------

func refreshCameras() {
	withCOM(COINIT_MULTITHREADED, func() { cams, _ = ListCameras() })
	cb := ctlByID[idCamera]
	sendMsg(cb, CB_RESETCONTENT, 0, 0)
	sel := pickCamera(cams, Camera{Name: cfg.CameraName, Link: cfg.CameraLink}, true)
	for _, c := range cams {
		sendMsg(cb, CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16(c.Name))))
	}
	if sel >= 0 {
		sendMsg(cb, CB_SETCURSEL, uintptr(sel), 0)
	}
	hasGoPro := false
	for _, c := range cams {
		if isGoPro(c.Name) {
			hasGoPro = true
		}
	}
	switch {
	case len(cams) == 0:
		setText(hHint, "Камеры не найдены. Подключите GoPro по USB и запустите приложение GoPro Webcam, затем нажмите «Обновить».")
	case !hasGoPro:
		setText(hHint, "GoPro не найдена — будет снимать выбранная камера. Чтобы появилась GoPro: подключите её по USB, запустите GoPro Webcam и нажмите «Обновить».")
	default:
		setText(hHint, "GoPro найдена. Нажмите «Пробный снимок», чтобы проверить.")
	}
}

func selectedCamera() Camera {
	i := int(int32(sendMsg(ctlByID[idCamera], CB_GETCURSEL, 0, 0)))
	if i >= 0 && i < len(cams) {
		return cams[i]
	}
	return Camera{}
}

func buildSettingsPage(note string) {
	clearPage()
	cfg, _ = loadConfig()
	headerSub = "Настройки"
	y := 96
	hStatus = label("", 24, y, 512, 20)
	y += 26
	checkbox("Защита включена", 24, y, 300, idEnabled, cfg.Enabled)
	y += 34

	label("Камера:", 24, y+5, 70, 20)
	ctl("COMBOBOX", "", WS_TABSTOP|WS_VSCROLL|CBS_DROPDOWNLIST, 0, 100, y, 316, 240, idCamera)
	button("Обновить", 424, y-1, 112, idRefresh, false)
	y += 34
	hHint = label("", 100, y, 436, 36)
	y += 42
	button("Пробный снимок", 100, y, 150, idTest, false)
	button("Доступ к камере в Windows…", 258, y, 220, idPrivacy, false)
	y += 44

	label("Фото за одну попытку:", 24, y+5, 160, 20)
	ctl("COMBOBOX", "", WS_TABSTOP|WS_VSCROLL|CBS_DROPDOWNLIST, 0, 190, y, 60, 200, idShots)
	for i := 1; i <= 5; i++ {
		sendMsg(ctlByID[idShots], CB_ADDSTRING, 0, uintptr(unsafe.Pointer(u16(strconv.Itoa(i)))))
	}
	sh := cfg.Shots
	if sh < 1 || sh > 5 {
		sh = 3
	}
	sendMsg(ctlByID[idShots], CB_SETCURSEL, uintptr(sh-1), 0)
	y += 36
	checkbox("Фотографировать также при каждой разблокировке (даже с верным ПИН)", 24, y, 512, idOnUnlock, cfg.OnUnlock)
	y += 36

	label("Папка с фото:", 24, y+5, 100, 20)
	ctl("EDIT", cfg.PhotoDir, WS_TABSTOP|ES_AUTOHSCROLL|ES_READONLY, WS_EX_CLIENTEDGE, 130, y+1, 210, 24, idFolder)
	button("Изменить…", 346, y, 92, idChange, false)
	button("Открыть", 444, y, 92, idOpen, false)
	y += 50

	label("Удалить программу: Параметры → Приложения → Харах", 24, y+5, 300, 20)
	button("Сохранить", 330, y, 100, idSave, true)
	button("Закрыть", 436, y, 100, idClose, false)
	resizeClient(pageW, y+48)

	refreshCameras()
	updateStatus(note)
}

func updateStatus(note string) {
	st := "Защита выключена"
	if taskExists(taskFail) {
		st = "● Защита работает: при неверном ПИН-коде будет сделано фото"
	}
	if note != "" {
		st = note
	}
	setText(hStatus, st)
}

func readForm() Config {
	c := cfg
	c.Enabled = checked(idEnabled)
	c.OnUnlock = checked(idOnUnlock)
	cam := selectedCamera()
	if cam.Name != "" {
		c.CameraName, c.CameraLink = cam.Name, cam.Link
	}
	c.Shots = int(int32(sendMsg(ctlByID[idShots], CB_GETCURSEL, 0, 0))) + 1
	if c.Shots < 1 {
		c.Shots = 3
	}
	c.PhotoDir = getText(ctlByID[idFolder])
	return c
}

func saveSettings() {
	c := readForm()
	os.MkdirAll(c.PhotoDir, 0755)
	if err := saveConfig(c); err != nil {
		msgBox(mainWnd, "Не удалось сохранить настройки:\n"+err.Error(), appName, MB_ICONERROR)
		return
	}
	if err := applyTasks(c); err != nil {
		msgBox(mainWnd, "Не удалось настроить автоматическую съёмку:\n"+err.Error(), appName, MB_ICONERROR)
		return
	}
	cfg = c
	updateStatus("")
	msgBox(mainWnd, "Настройки сохранены.", appName, MB_ICONINFO)
}

func startTest() {
	c := readForm()
	c.Fallback = false
	enable(idTest, false)
	setText(ctlByID[idTest], "Снимаю…")
	go func() {
		os.MkdirAll(c.PhotoDir, 0755)
		files, cam, err := shootAndSave(c, time.Now(), "TEST")
		asyncMu.Lock()
		asyncErr, asyncFile, asyncMsg = err, "", cam
		if len(files) > 0 {
			asyncFile = filepath.Join(c.PhotoDir, files[0])
		}
		asyncMu.Unlock()
		pPostMessageW.Call(mainWnd, msgTestDone, 0, 0)
	}()
}

func chooseFolder() {
	var name [260]uint16
	bi := browseInfo{Owner: mainWnd, DisplayName: &name[0], Title: u16("Куда сохранять фото?"), Flags: 0x1 | 0x40}
	pidl, _, _ := pSHBrowseForFolderW.Call(uintptr(unsafe.Pointer(&bi)))
	if pidl == 0 {
		return
	}
	var path [260]uint16
	pSHGetPathFromIDListW.Call(pidl, uintptr(unsafe.Pointer(&path[0])))
	pCoTaskMemFree.Call(pidl)
	if p := syscall.UTF16ToString(path[:]); p != "" {
		setText(ctlByID[idFolder], p)
	}
}

// ---------- окно ----------

func wndProc(hwnd, msg, wp, lp uintptr) uintptr {
	switch msg {
	case WM_COMMAND:
		switch int(wp & 0xFFFF) {
		case idInstall:
			startInstall()
		case idCancel, idClose:
			pDestroyWindow.Call(hwnd)
		case idRefresh:
			refreshCameras()
		case idTest:
			startTest()
		case idPrivacy:
			openPath("ms-settings:privacy-webcam")
		case idChange:
			chooseFolder()
		case idOpen:
			p := getText(ctlByID[idFolder])
			os.MkdirAll(p, 0755)
			openPath(p)
		case idSave:
			saveSettings()
		}
		return 0
	case msgInstallDone:
		asyncMu.Lock()
		err := asyncErr
		asyncMu.Unlock()
		if err != nil {
			msgBox(hwnd, "Установка не удалась:\n\n"+err.Error(), appName, MB_ICONERROR)
			enable(idInstall, true)
			enable(idCancel, true)
			setText(hStatus, "")
			return 0
		}
		buildSettingsPage("✔ Установка завершена. Проверьте камеру: «Пробный снимок».")
		return 0
	case msgTestDone:
		asyncMu.Lock()
		err, file, cam := asyncErr, asyncFile, asyncMsg
		asyncMu.Unlock()
		enable(idTest, true)
		setText(ctlByID[idTest], "Пробный снимок")
		switch {
		case err == ErrCameraDenied:
			if msgBox(hwnd, "Windows не даёт программам доступ к камере.\n\nОткрыть настройки и включить «Разрешить классическим приложениям доступ к камере»?",
				appName, MB_YESNO|MB_ICONWARNING) == IDYES {
				openPath("ms-settings:privacy-webcam")
			}
		case err == ErrNoCamera:
			msgBox(hwnd, "Камера не найдена. Подключите GoPro и запустите GoPro Webcam, затем нажмите «Обновить».", appName, MB_ICONWARNING)
		case err != nil:
			msgBox(hwnd, "Не получилось сделать снимок:\n\n"+err.Error(), appName, MB_ICONWARNING)
		default:
			setText(hStatus, fmt.Sprintf("✔ Снимок сделан камерой «%s»", cam))
			openPath(file)
		}
		return 0
	case WM_CTLCOLORSTATIC:
		pSetBkColor.Call(wp, sysColor(COLOR_WINDOW))
		if lp == hHint && hHint != 0 {
			pSetTextColor.Call(wp, 0x606060)
		}
		r, _, _ := pGetSysColorBrush.Call(COLOR_WINDOW)
		return r
	case WM_PAINT:
		var ps paintStruct
		hdc, _, _ := pBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		rc := rectT{0, 0, int32(s(pageW)), int32(s(80))}
		pFillRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), headerBrush)
		if hIcon != 0 {
			pDrawIconEx.Call(hdc, uintptr(s(20)), uintptr(s(16)), hIcon, uintptr(s(48)), uintptr(s(48)), 0, 0, 3)
		}
		pSetBkMode.Call(hdc, 1)
		pSetTextColor.Call(hdc, 0xFFFFFF)
		pSelectObject.Call(hdc, fontTitle)
		textOut(hdc, s(84), s(12), appName)
		pSetTextColor.Call(hdc, 0xD8C8B8)
		pSelectObject.Call(hdc, fontSmall)
		textOut(hdc, s(86), s(50), "Фото того, кто пытается войти в компьютер  ·  "+headerSub)
		pEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case WM_CLOSE:
		pDestroyWindow.Call(hwnd)
		return 0
	case WM_DESTROY:
		pPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := pDefWindowProcW.Call(hwnd, msg, wp, lp)
	return r
}

func sysColor(i int) uintptr {
	r, _, _ := pGetSysColor.Call(uintptr(i))
	return r
}

func textOut(hdc uintptr, x, y int, t string) {
	w, _ := syscall.UTF16FromString(t)
	pTextOutW.Call(hdc, uintptr(x), uintptr(y), uintptr(unsafe.Pointer(&w[0])), uintptr(len(w)-1))
	runtime.KeepAlive(w)
}

func runGUI(settings bool) {
	runtime.LockOSThread()
	pCoInitializeEx.Call(0, COINIT_APARTMENTTHREADED)

	icc := [2]uint32{8, 0x000040FF}
	pInitCommonControls.Call(uintptr(unsafe.Pointer(&icc)))
	if pGetDpiForSystem.Find() == nil {
		if d, _, _ := pGetDpiForSystem.Call(); d >= 96 {
			dpi = int(d)
		}
	}
	hInst, _, _ = pGetModuleHandleW.Call(0)
	fontN = mkFont(9, 400)
	fontTitle = mkFont(20, 700)
	fontSmall = mkFont(9, 400)
	headerBrush, _, _ = pCreateSolidBrush.Call(0x3A2A1E)
	hIcon, _, _ = pLoadImageW.Call(hInst, 1, 1, uintptr(s(48)), uintptr(s(48)), 0)
	smallIcon, _, _ := pLoadImageW.Call(hInst, 1, 1, uintptr(s(16)), uintptr(s(16)), 0)
	cursor, _, _ := pLoadCursorW.Call(0, 32512)
	bg, _, _ := pGetSysColorBrush.Call(COLOR_WINDOW)

	cls := u16("KharakhWindow")
	wc := wndClassEx{
		Style: 3, WndProc: syscall.NewCallback(wndProc), Instance: hInst,
		Icon: hIcon, IconSm: smallIcon, Cursor: cursor, Background: bg, ClassName: cls,
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	sw, _, _ := pGetSystemMetrics.Call(0)
	shh, _, _ := pGetSystemMetrics.Call(1)
	w, h := s(pageW+16), s(520)
	mainWnd, _, _ = pCreateWindowExW.Call(0, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(u16(appName))),
		WS_OVERLAPPED|WS_CAPTION|WS_SYSMENU|WS_MINIMIZEBOX,
		(sw-uintptr(w))/2, (shh-uintptr(h))/2, uintptr(w), uintptr(h), 0, 0, hInst, 0)

	if settings {
		buildSettingsPage("")
	} else {
		buildInstallPage()
	}
	pShowWindow.Call(mainWnd, 1)
	pUpdateWindow.Call(mainWnd)
	pSetForegroundWindow.Call(mainWnd)

	var m msgT
	for {
		r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		if ok, _, _ := pIsDialogMessageW.Call(mainWnd, uintptr(unsafe.Pointer(&m))); ok != 0 {
			continue
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}
