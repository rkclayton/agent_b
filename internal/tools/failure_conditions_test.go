package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"harness/internal/config"
	"harness/internal/session"
)

type classTestProcess struct {
	done chan struct{}
	err  error
}

func (p classTestProcess) Wait() (int, error) { <-p.done; return 0, p.err }
func (p classTestProcess) KillTree()          { close(p.done) }

func TestCommandWaitFailureClasses(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause error
		class string
	}{
		{"canceled", context.Canceled, FailureDenied}, {"access", fs.ErrPermission, FailureDenied}, {"input-output", errors.New("fixture I/O failure"), FailureInternal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cause := fmt.Errorf("synthetic wait: %w", tc.cause)
			process := classTestProcess{done: make(chan struct{}), err: cause}
			close(process.done)
			detail := waitShellProcess(t.Context(), process, false, 60, config.Shell{}, newLockedBuffer(t.Context()), "")
			if declaredClass(detail.Err) != tc.class || !errors.Is(detail.Err, tc.cause) {
				t.Fatalf("wait error %v class %q", detail.Err, declaredClass(detail.Err))
			}
		})
	}
	for _, partial := range []string{"", "partial output"} {
		process := classTestProcess{done: make(chan struct{})}
		output := newLockedBuffer(t.Context())
		_, _ = output.Write([]byte(partial))
		detail := waitShellProcess(t.Context(), process, false, 0, config.Defaults(t.TempDir()).Shell, output, "")
		if declaredClass(detail.Err) != FailureTimeout || !strings.Contains(detail.Err.Error(), partial) {
			t.Fatalf("timeout result %+v", detail)
		}
	}
}

func TestFileFailureClassSizeLimits(t *testing.T) {
	root := t.TempDir()
	edit, _, read, _ := testTools(root)
	chat := testSession(root, "a", "A")
	registry := New(NewFileIdentity(nil).Wrap(read), NewFileIdentity(nil).Wrap(edit))

	var data bytes.Buffer
	archive := zip.NewWriter(&data)
	entry, err := archive.Create("example.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = entry.Write([]byte("12345")); err != nil {
		t.Fatal(err)
	}
	if err = archive.Close(); err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, "example.zip", data.Bytes())
	cfg := config.Defaults(root)
	cfg.Tools.Attachments.MaxBytes = 4
	read.Configure(cfg)
	zipOut := registry.CallDetailed(t.Context(), chat, "read_file", map[string]any{"path": "example.zip"})
	if zipOut.OK || zipOut.FailureClass != FailureTooLarge || !strings.Contains(zipOut.Content, "4") {
		t.Fatalf("zip size %+v", zipOut)
	}

	chat.SkillStateRoot = filepath.Join(root, "state")
	target := writeFixture(t, chat.SkillStateRoot, "example/target.txt", []byte("x"))
	occupied := writeFixture(t, chat.SkillStateRoot, "example/used.bin", nil)
	if err := os.Truncate(occupied, session.SkillStateLimit-1); err != nil {
		t.Fatal(err)
	}
	quota := registry.CallDetailed(t.Context(), chat, "edit_file", map[string]any{"path": target, "old_string": "x", "new_string": "xx"})
	if quota.OK || quota.FailureClass != FailureTooLarge || !strings.Contains(quota.Content, "16 MiB") {
		t.Fatalf("skill quota %+v", quota)
	}
	if unchanged, err := os.ReadFile(target); err != nil || string(unchanged) != "x" {
		t.Fatalf("quota refusal changed file: %q %v", unchanged, err)
	}
}
