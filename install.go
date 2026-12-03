//go:build windows

package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
)

const (
	appName    = "Харах"
	appVersion = "1.0.1"
	uninstKey  = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Kharakh`
	taskFail   = `\Kharakh\FailedLogon`
	taskUnlock = `\Kharakh\Unlock`
)

func startMenuLink() string {
	return filepath.Join(knownFolder(&FOLDERID_CommonPrograms), appName+".lnk")
}
func desktopLink() string { return filepath.Join(knownFolder(&FOLDERID_Desktop), appName+".lnk") }

func isInstalled() bool {
	_, err := os.Stat(installedExe())
	return err == nil
}

func runningFromInstallDir() bool {
	exe, _ := os.Executable()
	return strings.EqualFold(filepath.Clean(exe), filepath.Clean(installedExe()))
}

type InstallOptions struct {
	OnUnlock bool
	Desktop  bool
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	var out *os.File
	for i := 0; i < 10; i++ { // файл может быть занят, если идёт съёмка
		out, err = os.Create(dst)
		if err == nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func doInstall(o InstallOptions) error {
	self, _ := os.Executable()
	if err := os.MkdirAll(installDir(), 0755); err != nil {
		return fmt.Errorf("не удалось создать папку %s: %v", installDir(), err)
	}
	if !strings.EqualFold(self, installedExe()) {
		if err := copyFile(self, installedExe()); err != nil {
			return fmt.Errorf("не удалось скопировать программу: %v", err)
		}
	}

	cfg, existed := loadConfig()
	cfg.OnUnlock = o.OnUnlock
	if !existed {
		cfg.Enabled = true
	}
	// сразу ищем GoPro
	var cams []Camera
	withCOM(COINIT_APARTMENTTHREADED, func() { cams, _ = ListCameras() })
	if cfg.CameraName == "" {
		for _, c := range cams {
			if isGoPro(c.Name) {
				cfg.CameraName, cfg.CameraLink = c.Name, c.Link
				break
			}
		}
	}
	os.MkdirAll(cfg.PhotoDir, 0755)
	if err := saveConfig(cfg); err != nil {
		return fmt.Errorf("не удалось сохранить настройки: %v", err)
	}

	// включаем запись входов в журнал безопасности (GUID = «Вход в систему», не зависит от языка Windows)
	runHidden(sys32("auditpol.exe"), "/set", "/subcategory:{0CCE9215-69AE-11D9-BED3-3080A77D2E5F}",
		"/success:enable", "/failure:enable")

	if err := applyTasks(cfg); err != nil {
		return err
	}

	var serr error
	withCOM(COINIT_APARTMENTTHREADED, func() {
		serr = createShortcut(startMenuLink(), installedExe(), "", "Харах — настройки")
		if o.Desktop {
			createShortcut(desktopLink(), installedExe(), "", "Харах — настройки")
		}
	})
	_ = serr

	size := uint32(0)
	if st, err := os.Stat(installedExe()); err == nil {
		size = uint32(st.Size() / 1024)
	}
	regWrite(uninstKey, map[string]interface{}{
		"DisplayName":     appName + " — фото при попытке входа",
		"DisplayVersion":  appVersion,
		"Publisher":       "Kharakh",
		"DisplayIcon":     installedExe() + ",0",
		"InstallLocation": installDir(),
		"UninstallString": `"` + installedExe() + `" /uninstall`,
		"NoModify":        uint32(1),
		"NoRepair":        uint32(1),
		"EstimatedSize":   size,
	})
	return nil
}

// ---------- задачи Планировщика ----------

func currentUserSID() string {
	t, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return ""
	}
	defer t.Close()
	u, err := t.GetTokenUser()
	if err != nil {
		return ""
	}
	s, _ := u.User.Sid.String()
	return s
}

func xmlEsc(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}

func taskXML(eventID, xpath, desc string) string {
	exe := installedExe()
	args := fmt.Sprintf(`/capture --event %s --user "$(TargetUserName)" --domain "$(TargetDomainName)" --logontype "$(LogonType)" --status "$(Status)" --substatus "$(SubStatus)"`, eventID)
	query := `<QueryList><Query Id="0" Path="Security"><Select Path="Security">` + xpath + `</Select></Query></QueryList>`
	return `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.4" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo><Author>Kharakh</Author><Description>` + xmlEsc(desc) + `</Description></RegistrationInfo>
  <Triggers>
    <EventTrigger>
      <Enabled>true</Enabled>
      <Subscription>` + xmlEsc(query) + `</Subscription>
      <ValueQueries>
        <Value name="TargetUserName">Event/EventData/Data[@Name='TargetUserName']</Value>
        <Value name="TargetDomainName">Event/EventData/Data[@Name='TargetDomainName']</Value>
        <Value name="LogonType">Event/EventData/Data[@Name='LogonType']</Value>
        <Value name="Status">Event/EventData/Data[@Name='Status']</Value>
        <Value name="SubStatus">Event/EventData/Data[@Name='SubStatus']</Value>
      </ValueQueries>
    </EventTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>` + currentUserSID() + `</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>Queue</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>false</StartWhenAvailable>
    <IdleSettings><StopOnIdleEnd>false</StopOnIdleEnd><RestartOnIdle>false</RestartOnIdle></IdleSettings>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>true</Hidden>
    <ExecutionTimeLimit>PT2M</ExecutionTimeLimit>
    <Priority>4</Priority>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>` + xmlEsc(exe) + `</Command>
      <Arguments>` + xmlEsc(args) + `</Arguments>
      <WorkingDirectory>` + xmlEsc(installDir()) + `</WorkingDirectory>
    </Exec>
  </Actions>
</Task>`
}

func writeUTF16(path, s string) error {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 2+len(u)*2)
	b[0], b[1] = 0xFF, 0xFE
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[2+i*2:], c)
	}
	return os.WriteFile(path, b, 0644)
}

func createTask(name, xml string) error {
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("kharakh_%d.xml", time.Now().UnixNano()))
	if err := writeUTF16(tmp, xml); err != nil {
		return err
	}
	defer os.Remove(tmp)
	out, err := runHidden(sys32("schtasks.exe"), "/Create", "/TN", name, "/XML", tmp, "/F")
	if err != nil {
		return fmt.Errorf("Планировщик заданий: %v\n%s", err, out)
	}
	return nil
}

func deleteTask(name string) { runHidden(sys32("schtasks.exe"), "/Delete", "/TN", name, "/F") }

func taskExists(name string) bool {
	_, err := runHidden(sys32("schtasks.exe"), "/Query", "/TN", name)
	return err == nil
}

func applyTasks(cfg Config) error {
	if !cfg.Enabled {
		deleteTask(taskFail)
		deleteTask(taskUnlock)
		return nil
	}
	if err := createTask(taskFail, taskXML("4625", "*[System[(EventID=4625)]]",
		"Харах: фото при неверном ПИН-коде или пароле")); err != nil {
		return err
	}
	if cfg.OnUnlock {
		xp := "*[System[(EventID=4624)]] and *[EventData[Data[@Name='LogonType']='7' or Data[@Name='LogonType']='11']]"
		return createTask(taskUnlock, taskXML("4624", xp, "Харах: фото при разблокировке"))
	}
	deleteTask(taskUnlock)
	return nil
}

// ---------- удаление ----------

func doUninstall() {
	cfg, _ := loadConfig()
	if msgBox(0, "Удалить программу «Харах»?\n\nСделанные фото останутся в папке:\n"+cfg.PhotoDir,
		appName, MB_YESNO|MB_ICONQUEST) != IDYES {
		return
	}
	deleteTask(taskFail)
	deleteTask(taskUnlock)
	os.Remove(startMenuLink())
	os.Remove(desktopLink())
	regDelete(uninstKey)
	os.RemoveAll(dataDir())

	msgBox(0, "Программа «Харах» удалена.", appName, MB_OK|MB_ICONINFO)
	// сама программа удаляется через пару секунд после закрытия этого окна
	cmd := exec.Command(sys32("cmd.exe"))
	cmd.Dir = os.TempDir()
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000,
		CmdLine: `"` + sys32("cmd.exe") + `" /c ping -n 3 127.0.0.1 >nul & rmdir /s /q "` + installDir() + `"`}
	cmd.Start()
}
