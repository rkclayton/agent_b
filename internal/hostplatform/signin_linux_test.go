package hostplatform

import (
	"os"
	"strings"
	"testing"
)

func TestLinuxSignInSwitch(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if enabled, err := SignInStartEnabled(); enabled || err != nil {
		t.Fatalf("initial: %v, %v", enabled, err)
	}
	command := SignInCommand("/tmp/fixture name/config.json", "/tmp/fixture name/data%")
	if !strings.Contains(command, `--data-root "/tmp/fixture name/data%%"`) {
		t.Fatal(command)
	}
	if err := SetSignInStart(true, command); err != nil {
		t.Fatal(err)
	}
	if enabled, err := SignInStartEnabled(); !enabled || err != nil {
		t.Fatalf("enabled: %v, %v", enabled, err)
	}
	path, _ := signInPath()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = file.WriteString("Hidden=true\n")
	_ = file.Close()
	if enabled, err := SignInStartEnabled(); enabled || err != nil {
		t.Fatalf("desktop disabled: %v, %v", enabled, err)
	}
	if err := SetSignInStart(false, command); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("autostart entry remains")
	}
}
