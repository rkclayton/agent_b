// Package capturing holds what the PC does with captures: the inbox a phone delivers to, the
// jobs a capture flow runs in a chat, the watched folders and the batch routes.
package capturing

import (
	"context"
	"path/filepath"
	"sync"

	"harness/internal/agent"
	"harness/internal/capture"
	"harness/internal/config"
	"harness/internal/events"
	"harness/internal/session"
	"harness/internal/skills"
	"harness/internal/tools"
)

// Captures owns the capture jobs in flight, the folder watch and the batch route lock.
type Captures struct {
	Jobs      Jobs
	batchMu   sync.Mutex
	routeMu   sync.Mutex
	reviewMu  sync.Mutex
	review    *routeReviewIndex
	stopWatch func()
	host      func() Deps
	router    captureRouter
}

// Deps is what captures use from the rest of the program.
type Deps struct {
	// Profile is the current profile's root; Protected are the folders a route never reaches.
	Profile   string
	Protected []string
	// Lock is held while captures change what an agent may see.
	Lock interface {
		sync.Locker
		TryLock() bool
	}
	Offers       func() []skills.Skill
	Kinds        func() []skills.Skill
	RouteModel   func() *config.Connection
	RouteService RouteService
	OperatorRoot string
	Bus          *events.Bus
	Scheduler    *agent.Scheduler
	Registry     *session.Registry
	DefaultAgent func() string
	// RunDone is a finished run's result line, when chat's run ended done.
	RunDone func(chat, run string) (string, bool)
	// Send submits a capture to chat as device would and answers the submission.
	Send func(device string, record capture.Record, chat, instruction string) (agent.SubmitResult, bool)
}

type RouteService interface {
	CaptureService(string) (tools.CaptureServiceInfo, bool)
	SendCapture(context.Context, tools.CaptureServiceRequest) tools.CaptureServiceReply
}

// Use names where captures find the rest of the program, read at each call.
func (c *Captures) Use(host func() Deps) { c.host = host }

func (c *Captures) deps() Deps {
	if c.host == nil {
		return Deps{Lock: &sync.Mutex{}}
	}
	return c.host()
}

// Root is the profile's capture folder.
func (c *Captures) Root() string { return filepath.Join(c.deps().Profile, "captures") }

// Close stops the folder watch and waits for every job monitor.
func (c *Captures) Close() {
	if c.stopWatch != nil {
		c.stopWatch()
	}
	c.router.close()
	c.Jobs.Close()
}

// Offer is the installed capture flow named name, if one is offered.
func (c *Captures) Offer(name string) *skills.Skill {
	d := c.deps()
	if d.Offers == nil {
		return nil
	}
	for _, offer := range d.Offers() {
		if offer.Capture.Name == name {
			return &offer
		}
	}
	return nil
}

func problem(status int, detail string) (int, any) {
	return status, map[string]string{"error": detail}
}
