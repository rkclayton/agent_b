//go:build linux || darwin

package hostplatform

import (
	"os"
	"testing"
	"time"
)

func TestLinuxBrowserPrivateDescriptors(t *testing.T) {
	commands, input, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	output, replies, err := os.Pipe()
	if err != nil {
		commands.Close()
		t.Fatal(err)
	}
	defer output.Close()
	pid, err := StartBrowserProcess("/bin/sh", []string{"-c", `read -r value <&3; printf '%s' "$value" >&4; read -r more <&3`}, t.TempDir(), []*os.File{commands, replies}, nil)
	commands.Close()
	replies.Close()
	if err != nil {
		t.Fatal(err)
	}
	defer KillCommandGroup(pid)
	created := ProcessCreated(pid)
	if created == 0 || !ProcessRunning(pid, created) {
		t.Fatal("browser process identity missing")
	}
	if _, err := input.WriteString("fixture\n"); err != nil {
		t.Fatal(err)
	}
	if err := output.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 7)
	if _, err := output.Read(got); err != nil || string(got) != "fixture" {
		t.Fatalf("private descriptors did not round trip: %v", err)
	}
}

func TestBrowserStartupDiagnosticClassifiesWithoutContent(t *testing.T) {
	d := &BrowserStartupDiagnostic{}
	_, _ = d.Write([]byte("private fixture path: No usable sand"))
	_, _ = d.Write([]byte("box!"))
	if got := d.Failure(); got != "Chromium sandbox unavailable; configure the browser's sandbox on this host" {
		t.Fatalf("unexpected diagnosis: %q", got)
	}
}
