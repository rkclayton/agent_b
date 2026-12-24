package hostplatform

import (
	"os"
	"path/filepath"
	"strings"
)

func signInPath() (string, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "autostart", "agentb.desktop"), nil
}

func SignInStartEnabled() (bool, error) {
	path, err := signInPath()
	if err != nil {
		return false, err
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "Hidden=true" || strings.TrimSpace(line) == "X-GNOME-Autostart-enabled=false" {
			return false, nil
		}
	}
	return true, nil
}

func SignInCommand(config, data string) string {
	// Desktop Entry Exec quoting is distinct from shell quoting. The launcher
	// runs arguments directly and percent codes must be escaped as literals.
	quote := func(value string) string {
		value = strings.NewReplacer(`\`, `\\\\`, `"`, `\\"`, "$", `\\$`, "`", "\\\\`", "%", "%%", "\n", `\n`, "\r", `\r`).Replace(value)
		return `"` + value + `"`
	}
	return "/usr/bin/agentb-desktop --window --config " + quote(config) + " --data-root " + quote(data)
}

func SetSignInStart(enabled bool, command string) error {
	path, err := signInPath()
	if err != nil {
		return err
	}
	if !enabled {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".agentb-*.desktop")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString("[Desktop Entry]\nType=Application\nName=agent_b\nExec=" + command + "\nIcon=agentb\nTerminal=false\n")
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return AtomicReplace(file.Name(), path)
}
