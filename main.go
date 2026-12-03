//go:build windows

package main

import "os"

func main() {
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "/capture" {
		// запуск из Планировщика: без окон, без прав администратора
		os.Exit(captureMode(args[1:]))
	}
	if !isAdmin() {
		relaunchElevated(args)
		return
	}
	if len(args) > 0 && args[0] == "/uninstall" {
		doUninstall()
		return
	}
	runGUI(runningFromInstallDir())
}
