package broker

import (
	"net"
	"strings"
	"testing"
	"time"
)

func TestLANClosureIsNotAnHourOfSilence(t *testing.T) {
	for _, side := range []string{"peer", "local"} {
		t.Run(side, func(t *testing.T) {
			a, b := net.Pipe()
			defer b.Close()
			c := newLANChannel(a, 0)
			defer c.Close()
			c.start(func([]byte) {})
			if side == "local" {
				_ = c.Close()
			} else {
				_ = b.Close()
			}
			for end := time.Now().Add(time.Second); routeClosure(c) == "" && time.Now().Before(end); {
				time.Sleep(time.Millisecond)
			}
			silent := c.Silent(time.Now())
			line := routeLossMessage(RouteLAN, silent, routeClosure(c))
			if silent >= time.Hour || !strings.Contains(line, "closed by="+side) || strings.Contains(line, "silent_s") {
				t.Fatal(line, silent)
			}
		})
	}
}
