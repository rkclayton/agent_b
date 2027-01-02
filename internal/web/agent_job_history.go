package web

import (
	"context"
	"log"
	"strings"
	"time"

	"harness/internal/agent"
	"harness/internal/chats"
	"harness/internal/projection"
)

// Run outside the request and rendering paths, under the server lifetime.
func (s *Server) keepJobHistory(ctx context.Context) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		s.reviewJobs(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func oldJob(row projection.Snapshot, now time.Time) bool {
	if row.AgentJob == nil || row.Run.Status != "idle" || row.PendingApproval != nil || row.QueuedMessages != 0 || row.ModelUnreachable != nil || row.Stale {
		return false
	}
	last, err := time.Parse(time.RFC3339Nano, chats.LatestActivity(row))
	return err == nil && !last.After(now.Add(-7*24*time.Hour))
}

func (s *Server) reviewJobs(ctx context.Context, now time.Time) {
	project, _ := s.projectionView()
	if project == nil || s.chats.Store() == nil {
		return
	}
	archived := s.chats.ArchivedIDs()
	for id, row := range project.CurrentList("-") {
		if ctx.Err() != nil {
			return
		}
		if row.AgentJob == nil || row.Closed {
			continue
		}
		legacy := !row.NamePinned && strings.HasPrefix(row.Label, "From "+row.AgentJob.From+":")
		due := !archived[id] && oldJob(row, now)
		if !legacy && !due {
			continue
		}
		current, _ := s.projectionView()
		if current != project {
			return
		}
		item, ok := s.registry.Get(id)
		if !ok || item.IsRunning() {
			continue
		}
		if legacy {
			for _, m := range item.MessagesCopy() {
				if m.Role != "user" {
					continue
				}
				if label := agent.JobName(m.Content); label != "" {
					if err := s.registry.RenameBy(id, label, "c"); err != nil {
						log.Printf("agent network: step=rename class=%T", err)
					}
				}
				break
			}
		}
		if due {
			if _, _, err := s.chats.Act(ctx, chats.TreeInput{Action: "archive", ID: id}, false); err != nil {
				log.Printf("agent network: step=archive class=%T", err)
			}
		}
	}
}
