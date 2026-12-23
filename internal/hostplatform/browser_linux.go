package hostplatform

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

func ProcessCreated(pid int) int64 {
	if pid <= 0 {
		return 0
	}
	content, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0
	}
	end := strings.LastIndexByte(string(content), ')')
	if end < 0 {
		return 0
	}
	fields := strings.Fields(string(content[end+1:]))
	if len(fields) < 20 || fields[0] == "Z" || fields[0] == "X" {
		return 0
	}
	created, _ := strconv.ParseInt(fields[19], 10, 64)
	return created
}
func ProcessRunning(pid int, created int64) bool {
	observed := ProcessCreated(pid)
	return observed != 0 && (created == 0 || observed == created)
}
