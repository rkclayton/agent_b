package modelinstall

// Item 3de: an installed model can be started again with a larger window, when its memory
// allows one and he presses the button that says so.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
)

const contextArgument = "--ctx-size"

func argumentAfter(args []string, name string) (int, bool) {
	for i, arg := range args {
		if arg == name && i+1 < len(args) {
			return i + 1, true
		}
	}
	return 0, false
}

// largestWindow is what the installer would choose for this model in the memory it measured.
func largestWindow(s Spec) int {
	at, ok := argumentAfter(s.Args, "-m")
	if !ok {
		return 0
	}
	var measured ContextSizing
	body, err := os.ReadFile(filepath.Join(filepath.Dir(s.Args[at]), "context-sizing.json"))
	if err != nil || json.Unmarshal(body, &measured) != nil {
		return 0
	}
	metadata, err := readGGUFMetadata(s.Args[at])
	if err != nil {
		return 0
	}
	sizing, err := computeContext(measured.WeightsBytes, measured.AvailableBytes, metadata)
	if err != nil {
		return 0
	}
	return sizing.NCtx
}

// Larger is the larger window this model could be started with, or 0. It never changes
// anything. The model's header is read once for each installed model.
func (c *Controller) Larger(id string) int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	e := c.entries[id]
	if e == nil || e.spec.StartCommand != "" {
		c.mu.Unlock()
		return 0
	}
	spec, largest := e.spec, e.largest
	c.mu.Unlock()
	if largest == nil {
		found := largestWindow(spec)
		largest = &found
		c.mu.Lock()
		e.largest = largest
		c.mu.Unlock()
	}
	at, ok := argumentAfter(spec.Args, contextArgument)
	if !ok {
		return 0
	}
	if now, err := strconv.Atoi(spec.Args[at]); err != nil || *largest <= now {
		return 0
	}
	return *largest
}

// StartLarger stops an idle installed model and starts it with its larger window. A model a
// run is using, or one that is loading, is left alone.
func (c *Controller) StartLarger(id string) (int, error) {
	window := c.Larger(id)
	if window == 0 {
		return 0, errors.New("This model has no larger size on this machine")
	}
	c.mu.Lock()
	e := c.entries[id]
	if e == nil || e.active > 0 || e.done != nil || e.asyncDone != nil || e.removing {
		c.mu.Unlock()
		return 0, errors.New("The model is in use. Try again when the reply is finished")
	}
	spec := e.spec
	spec.Args = append([]string(nil), spec.Args...)
	at, _ := argumentAfter(spec.Args, contextArgument)
	spec.Args[at] = strconv.Itoa(window)
	if e.process != nil {
		if err := e.stopProcess(); err != nil {
			c.mu.Unlock()
			return 0, err
		}
		e.process = nil
	}
	if err := SaveSpec(spec); err != nil {
		c.mu.Unlock()
		return 0, err
	}
	if _, err := writeAutostart("", spec.Root, spec.Executable, spec.Args); err != nil {
		c.mu.Unlock()
		return 0, err
	}
	e.spec = spec
	c.set(e, "stopped", "requested")
	c.mu.Unlock()
	return window, c.BeginStart(id)
}
