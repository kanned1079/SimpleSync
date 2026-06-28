package tray

import (
	"SimpleSync/pkg/config"
	"SimpleSync/pkg/watcher"
	_ "embed"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/getlantern/systray"
)

//go:embed icon.ico
var iconBytes []byte

// StartTrayDaemon starts the fsnotify watcher daemon and adds a system tray icon in the taskbar.
func StartTrayDaemon(cfg *config.Config, configPath, dbPath string) {

	// We pass a function that captures config parameters
	onReady := func() {
		systray.SetIcon(iconBytes)
		systray.SetTooltip("SimpleSync File Synchronization Daemon")

		// Create menu items
		mStatus := systray.AddMenuItem("Open TUI Manager", "Open terminal interface to manage and sync")
		mEditConfig := systray.AddMenuItem("Edit config.yaml", "Open config.yaml in default editor")
		mShowLogs := systray.AddMenuItem("View simplesync.log", "Open TUI session log file")
		systray.AddSeparator()
		mQuit := systray.AddMenuItem("Exit Daemon", "Stop monitoring and close SimpleSync")

		// Start the watcher daemon in background
		d := watcher.NewWatcherDaemon(cfg, dbPath)
		go d.Start()

		// Event listener loop for menu selections
		go func() {
			for {
				select {
				case <-mStatus.ClickedCh:
					launchTUITerminal(configPath, dbPath)

				case <-mEditConfig.ClickedCh:
					openFileWithDefaultEditor(configPath)

				case <-mShowLogs.ClickedCh:
					openFileWithDefaultEditor("simplesync.log")

				case <-mQuit.ClickedCh:
					d.Stop()
					systray.Quit()
					return
				}
			}
		}()
	}

	onExit := func() {
		log.Println("Systray exiting.")
	}

	// Start the systray blocking loop
	systray.Run(onReady, onExit)
}

func getExecutablePath() string {
	exe, err := os.Executable()
	if err != nil {
		return "./simplesync"
	}
	return exe
}

// launchTUITerminal opens a new native OS terminal window and runs the interactive TUI.
func launchTUITerminal(configPath, dbPath string) {
	executable, err := filepath.Abs(getExecutablePath())
	if err != nil {
		executable = "simplesync"
	}

	cfgAbs, _ := filepath.Abs(configPath)
	dbAbs, _ := filepath.Abs(dbPath)

	var cmd *exec.Cmd

	switch runtime.GOOS {
	case "windows":
		// cmd.exe /c start cmd.exe /k "exe sync --config cfg --db db"
		arg := fmt.Sprintf("start cmd.exe /k \"\"%s\" sync --config \"%s\" --db \"%s\"\"", executable, cfgAbs, dbAbs)
		cmd = exec.Command("cmd.exe", "/c", arg)

	case "darwin":
		// Use osascript (AppleScript) to open Terminal app and run the command
		script := fmt.Sprintf("tell application \"Terminal\" to do script \"\\\"%s\\\" sync --config \\\"%s\\\" --db \\\"%s\\\"\"", executable, cfgAbs, dbAbs)
		cmd = exec.Command("osascript", "-e", script)

	case "linux":
		// Try gnome-terminal or x-terminal-emulator
		terminals := [][]string{
			{"gnome-terminal", "--", executable, "sync", "--config", cfgAbs, "--db", dbAbs},
			{"konsole", "-e", executable, "sync", "--config", cfgAbs, "--db", dbAbs},
			{"xfce4-terminal", "-e", executable + " sync --config " + cfgAbs + " --db " + dbAbs},
			{"x-terminal-emulator", "-e", executable + " sync --config " + cfgAbs + " --db " + dbAbs},
		}

		for _, t := range terminals {
			c := exec.Command(t[0], t[1:]...)
			if err := c.Start(); err == nil {
				return
			}
		}
		log.Println("Could not find a supported terminal emulator on Linux to launch TUI.")
		return
	}

	if cmd != nil {
		if err := cmd.Start(); err != nil {
			log.Printf("Failed to launch terminal window: %v\n", err)
		}
	}
}

// openFileWithDefaultEditor opens a file using the OS-default handler (Notepad, TextEdit, etc.)
func openFileWithDefaultEditor(path string) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = path
	}

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("cmd.exe", "/c", "start", absPath)
	case "darwin":
		cmd = exec.Command("open", absPath)
	case "linux":
		cmd = exec.Command("xdg-open", absPath)
	}

	if cmd != nil {
		_ = cmd.Run()
	}
}
