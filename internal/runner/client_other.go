//go:build !windows

package runner

import (
	"context"
	"errors"
	"io"
)

var unavailable = errors.New("Contained is unavailable on this platform")

type Process struct{}

func Start(context.Context, Request, io.Writer) (*Process, error) { return nil, unavailable }
func (*Process) Wait() (int, error)                               { return -1, unavailable }
func (*Process) KillTree()                                        {}
func (*Process) WriteInput([]byte) error                          { return unavailable }
func Run(context.Context, Request, io.Writer) (int, error)        { return -1, unavailable }
