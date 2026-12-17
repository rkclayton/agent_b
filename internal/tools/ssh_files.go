package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"harness/internal/config"
	"harness/internal/credential"
	"harness/internal/quietproc"
)

func sshHostSchema() map[string]any {
	return map[string]any{"type": "string", "description": "Optional host alias from your SSH config, using its key login."}
}

func sshQuote(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }

func sshFileTarget(args map[string]any) (string, string, error) {
	host, _ := args["host"].(string)
	for _, entry := range credential.SSHHosts(host) {
		if host == "" || !strings.EqualFold(entry.Name, host) {
			continue
		}
		path, _ := args["path"].(string)
		if len(path) > 4096 || strings.ContainsRune(path, 0) {
			return "", "", failuref(FailureInvalidArgs, "SSH path is invalid")
		}
		if credential.IsStoragePath(path) {
			return "", "", failuref(FailureDenied, "credential storage is not a file-tool target")
		}
		if strings.HasPrefix(path, "~/") {
			return entry.Name, `"$HOME"/` + sshQuote(path[2:]), nil
		}
		if !strings.HasPrefix(path, "/") {
			path = "./" + path
		}
		return entry.Name, sshQuote(path), nil
	}
	return "", "", failuref(FailureInvalidArgs, "host must be an alias from the SSH config")
}

// sshFileOutput runs a fixed read-only command with no prompts or forwarding.
// Bounds apply even if a host returns more data than the command asked for.
var sshFileOutput = func(parent context.Context, host, program string, capBytes int) (string, bool, error) {
	ctx, cancel := context.WithTimeout(parent, contentSearchTimeout)
	defer cancel()
	cmd := quietproc.Quiet(exec.CommandContext(ctx, "ssh", "-T", "-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=yes", "-o", "ClearAllForwardings=yes", "-o", "PermitLocalCommand=no",
		"-o", "ConnectTimeout=8", "--", host, program))
	cmd.WaitDelay = time.Second
	pipe, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		return "", false, failuref(FailureInternal, "could not start OpenSSH")
	}
	closeJob, err := quietproc.BindLifetime(cmd)
	if err != nil {
		cancel()
		_ = pipe.Close()
		_ = cmd.Wait()
		return "", false, failuref(FailureInternal, "could not bind the OpenSSH process")
	}
	defer closeJob()
	stop := context.AfterFunc(ctx, func() { _ = pipe.Close() })
	defer stop()
	data, readErr := io.ReadAll(io.LimitReader(pipe, int64(capBytes)+1))
	if len(data) > capBytes {
		cancel()
		_ = pipe.Close()
		_ = cmd.Wait()
		return string(data[:capBytes]), true, nil
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 44 {
		return "", false, failuref(FailureNotFound, "SSH path is unavailable or has the wrong type")
	}
	if err != nil || readErr != nil {
		return "", false, failuref(FailureInternal, "SSH file request failed; check the connection, host key and file permissions")
	}
	return string(data), false, nil
}

func readSSHFile(ctx context.Context, args map[string]any, cfg config.ReadFileTool) (string, error) {
	if err := validateReadSelection(args); err != nil {
		return "", err
	}
	host, path, err := sshFileTarget(args)
	if err != nil {
		return "", err
	}
	if _, ok := args["windows"]; ok {
		return "", failuref(FailureInvalidArgs, "use one line or byte window per SSH read")
	}
	if args["visualization_only"] == true || args["structured_only"] == true {
		return "", failuref(FailureInvalidArgs, "use a text window for an SSH read")
	}
	program := "p=" + path + `; test -f "$p" && test -r "$p" || exit 44; `
	if lineMode(args) {
		start, count := number(args["line"], 1), number(args["lines"], 200)
		if start < 1 || count < 1 || count > 2000 || start > int(^uint(0)>>1)-count {
			return "", failuref(FailureInvalidArgs, "use a positive starting line and 1 to 2000 lines")
		}
		program += fmt.Sprintf(`LC_ALL=C awk 'NR >= %d && NR < %d {print} END {print NR}' < "$p"`, start, start+count)
		raw, capped, err := sshFileOutput(ctx, host, program, 1<<20)
		if err != nil {
			return "", err
		}
		if capped {
			return "", failuref(FailureTooLarge, "SSH window exceeds 1 MiB; request fewer lines or a byte window")
		}
		lines := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
		total, err := strconv.Atoi(lines[len(lines)-1])
		if err != nil || !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
			return "", failuref(FailureInvalidArgs, "SSH read requires a UTF-8 text file")
		}
		return formatNumberedReadLines(lines[:len(lines)-1], start, total)
	}
	offset, limit := number(args["offset"], 1), min(number(args["limit"], cfg.DefaultLimit), cfg.MaxLimit)
	if offset < 1 || limit < 1 {
		return "", failuref(FailureInvalidArgs, "offset and limit must be positive")
	}
	program += fmt.Sprintf(`LC_ALL=C wc -c < "$p" || exit 45; head -c %[1]d < "$p" | wc -l; last=$(head -c %[1]d < "$p" | tail -c 1 | od -An -tu1); printf '%%s\n' "$last"; tail -c +%[2]d < "$p" | head -c %[3]d`, offset-1, offset, limit+4)
	raw, capped, err := sshFileOutput(ctx, host, program, limit+128)
	if err != nil {
		return "", err
	}
	parts := strings.SplitN(raw, "\n", 4)
	if capped || len(parts) != 4 {
		return "", failuref(FailureInternal, "SSH byte window was incomplete")
	}
	total, sizeErr := strconv.Atoi(strings.TrimSpace(parts[0]))
	line, lineErr := strconv.Atoi(strings.TrimSpace(parts[1]))
	if sizeErr != nil || lineErr != nil || offset-1 > total {
		return "", failuref(FailureInvalidArgs, "offset exceeds the SSH file size")
	}
	text := parts[3]
	if strings.ContainsRune(text, 0) {
		return "", failuref(FailureInvalidArgs, "SSH read requires a UTF-8 text file")
	}
	// The lookahead may end inside a rune. Keep only its complete prefix.
	for i := 0; i < 3 && len(text) > limit && !utf8.ValidString(text); i++ {
		text = text[:len(text)-1]
	}
	window, err := windowUTF8(text, 1, limit)
	if err != nil {
		return "", err
	}
	window.Offset, window.TotalBytes = offset, total
	window.More = window.Bytes < total-(offset-1)
	if window.More {
		if window.Bytes == 0 {
			return "", failuref(FailureInternal, "SSH file changed while reading; retry at the same offset")
		}
		window.NextOffset = offset + window.Bytes
	}
	startMid := offset > 1 && strings.TrimSpace(parts[2]) != "10"
	endMid := window.More && !strings.HasSuffix(window.Content, "\n")
	return formatNumberedByteWindow(window, line+1, startMid, endMid), nil
}

func searchSSHFiles(ctx context.Context, args map[string]any, limit, maxLineChars int) CallDetail {
	host, path, err := sshFileTarget(args)
	if err != nil {
		return CallDetail{Err: err}
	}
	pattern, _ := args["pattern"].(string)
	if pattern == "" || len(pattern) > 4096 || strings.ContainsRune(pattern, 0) {
		return CallDetail{Err: failuref(FailureInvalidArgs, "a bounded search pattern is required")}
	}
	if _, ok := args["cursor"]; ok {
		return CallDetail{Err: failuref(FailureInvalidArgs, "narrow an SSH search by path or pattern instead of using a local cursor")}
	}
	contextLines, err := searchContextLines(args)
	if err != nil {
		return CallDetail{Err: err}
	}
	names := searchTarget(args) == "name"
	program := "p=" + path + `; test -e "$p" || exit 44; `
	if names {
		program += `find "$p" -name ` + sshQuote(pattern) + " -print0"
	} else {
		program += fmt.Sprintf("LC_ALL=C grep -rHnIE --null -C %d ", contextLines)
		if glob, _ := args["glob"].(string); glob != "" {
			if len(glob) > 4096 || strings.ContainsRune(glob, 0) {
				return CallDetail{Err: failuref(FailureInvalidArgs, "SSH search glob is invalid")}
			}
			program += "--include=" + sshQuote(glob) + " "
		}
		program += "-e " + sshQuote(pattern) + ` -- "$p"; case $? in 0|1) ;; *) exit 45;; esac`
	}
	raw, capped, err := sshFileOutput(ctx, host, program, 512<<10)
	if err != nil {
		return CallDetail{Err: err}
	}
	results, matches := make([]string, 0, limit), 0
	for raw != "" {
		if !names {
			raw = strings.TrimPrefix(raw, "--\n")
		}
		path, rest, found := strings.Cut(raw, "\x00")
		if !found {
			break
		}
		path = strings.TrimPrefix(path, "./")
		match, result := true, path
		if !names {
			line, tail, complete := strings.Cut(rest, "\n")
			if !complete {
				break
			}
			rest = tail
			i := strings.IndexAny(line, ":-")
			if i < 1 {
				raw = rest
				continue
			}
			match = line[i] == ':'
			result = path + ":" + line[:i+1] + " " + clipSearchLine(line[i+1:], maxLineChars)
		}
		raw = rest
		if credential.IsStoragePath(path) {
			continue
		}
		if match && matches == limit || len(results) >= limit*(2*contextLines+1) {
			capped = true
			break
		}
		if match {
			matches++
		}
		results = append(results, result)
	}
	status, result := "complete", "no matches"
	if capped {
		status = "limit reached"
	}
	if len(results) != 0 {
		result = strings.Join(results, "\n")
	}
	heading := fmt.Sprintf("[search %s; %d results returned]", status, matches)
	return CallDetail{Content: heading + "\n" + result, Metadata: map[string]any{"search_status": status,
		"search_heading": heading, "partial": capped, "truncated": capped, "matches": matches, "cursor": ""}}
}

func listSSHDir(ctx context.Context, args map[string]any, depth, capEntries int, ignored map[string]bool) (string, error) {
	host, path, err := sshFileTarget(args)
	if err != nil {
		return "", err
	}
	program := fmt.Sprintf(`cd %s || exit 44; find . -mindepth 1 -maxdepth %d -exec sh -c 'for p do if [ -d "$p" ] && [ ! -L "$p" ]; then printf "d%%s\\000" "$p"; else printf "f%%s\\000" "$p"; fi; done' sh {} +`, path, depth)
	raw, capped, err := sshFileOutput(ctx, host, program, 1<<20)
	if err != nil {
		return "", err
	}
	type entry struct{ path, label string }
	entries := []entry{}
	for record := range strings.SplitSeq(raw[:strings.LastIndexByte(raw, 0)+1], "\x00") {
		if len(record) < 4 {
			continue
		}
		parts := strings.Split(record[3:], "/")
		skip := false
		for index, name := range parts {
			skip = skip || ((index < len(parts)-1 || record[0] == 'd') && ignored[name]) || credential.IsStoragePath(name)
		}
		if skip {
			continue
		}
		name := parts[len(parts)-1]
		if record[0] == 'd' {
			name += "/"
		}
		entries = append(entries, entry{record[3:], strings.Repeat("  ", len(parts)-1) + name})
	}
	sort.Slice(entries, func(i, j int) bool { return searchSortKey(entries[i].path) < searchSortKey(entries[j].path) })
	labels := make([]string, 0, min(len(entries), capEntries)+1)
	for _, entry := range entries[:min(len(entries), capEntries)] {
		labels = append(labels, entry.label)
	}
	if len(entries) > capEntries || capped {
		labels = append(labels, "[… more entries]")
	}
	if len(labels) == 0 {
		return "directory is empty", nil
	}
	return strings.Join(labels, "\n"), nil
}
