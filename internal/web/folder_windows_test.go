//go:build windows

package web

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"harness/internal/quietproc"
)

func TestWindowsFolderPickerDistinguishesCancelAndFailure(t *testing.T) {
	tests := []struct {
		code   int
		output string
		want   string
	}{
		{code: 2},
		{code: 3, output: "80070005", want: "Windows could not load the folder dialog (0x80070005)"},
		{code: 4, want: "The Agent_b window closed before the folder dialog opened"},
		{code: 5, output: `C:\private\folder`, want: "Windows could not open the folder dialog"},
		{code: 6, want: "Windows returned no selected folder"},
		{code: 1, want: "The folder dialog process exited with code 1"},
	}
	for _, test := range tests {
		t.Run(strconv.Itoa(test.code), func(t *testing.T) {
			cmd := quietproc.Quiet(exec.Command("cmd.exe", "/d", "/c", "exit", strconv.Itoa(test.code)))
			childErr := cmd.Run()
			path, err := folderPickerResult(test.output, childErr)
			if path != "" || (err == nil && test.want != "") || (err != nil && err.Error() != test.want) {
				t.Fatalf("path=%q error=%v, want no path and error %q", path, err, test.want)
			}
		})
	}
	const path = `C:\a folder\résumé`
	if got, err := folderPickerResult(path, nil); got != path || err != nil {
		t.Fatalf("path=%q error=%v", got, err)
	}
}

func TestWindowsFolderPickerReportsAnAbandonedRequest(t *testing.T) {
	SetFolderPickerOwner(1)
	t.Cleanup(func() { SetFolderPickerOwner(0) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if path, err := nativeFolderPicker(ctx, ""); path != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("path=%q error=%v, want context cancellation", path, err)
	}
}

func TestWindowsFolderPickerLogsOneReasonWithoutThePath(t *testing.T) {
	var lines bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&lines)
	t.Cleanup(func() { log.SetOutput(previous) })
	request := httptest.NewRequest(http.MethodPost, "/api/folder-picker", strings.NewReader(`{"initial":"C:/private/folder"}`))
	response := httptest.NewRecorder()
	(&Server{}).folderPicker(response, request)
	const reason = "Open the Agent_b window to choose a folder"
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), reason) {
		t.Fatalf("response=%d %s", response.Code, response.Body.String())
	}
	if !strings.Contains(lines.String(), "folder picker: "+reason) || strings.Count(lines.String(), "\n") != 1 || strings.Contains(lines.String(), "private") {
		t.Fatalf("unexpected folder picker log: %s", lines.String())
	}
}
