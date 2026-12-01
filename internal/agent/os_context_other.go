//go:build !windows

package agent

import (
	"fmt"
	"time"
)

func operatingSystemContext(at time.Time) string {
	zone, offset := at.Zone()
	return fmt.Sprintf("timezone %s (UTC%+d)", zone, offset/3600)
}
