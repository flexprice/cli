package auth

import (
	"os/exec"
	"runtime"
)

// InSSH reports whether the process runs inside an SSH session, where a local
// browser launch would open on the wrong machine.
func InSSH(getenv func(string) string) bool {
	return getenv("SSH_CONNECTION") != "" || getenv("SSH_TTY") != ""
}

// BrowserCommand returns the command that opens target in the default browser.
func BrowserCommand(goos, target string) (name string, args []string) {
	switch goos {
	case "darwin":
		return "open", []string{target}
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", target}
	default:
		return "xdg-open", []string{target}
	}
}

// OpenBrowser starts the browser without going through a shell, so the URL is
// never interpreted.
func OpenBrowser(target string) error {
	name, args := BrowserCommand(runtime.GOOS, target)
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
