package web

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"harness/internal/capturing"
	"harness/internal/chats"
	"harness/internal/projection"
	"harness/internal/session"
)

// chatDeps is where the chat operations find the rest of the server, read at each call.
func (s *Server) chatDeps() chats.Deps {
	return chats.Deps{
		Bus: s.bus, Projector: s.projector, Writers: s.writers, Runner: s.runner,
		Scheduler: s.scheduler, Schedules: s.schedules, FileUndo: s.fileUndo,
		Root: filepath.Join(s.profileRoot(), "chats"), View: s.projectionView,
		DefaultAgent: func() string {
			s.mu.RLock()
			defer s.mu.RUnlock()
			return s.cfg.DefaultAgentID()
		},
		NewChatFallback: func(agentID, role string) string {
			cfg := s.ConfigSnapshot()
			preferred, _ := cfg.AgentConnection(agentID, role)
			return s.checks.NewChatFallback(preferred, cfg.Connections)
		},
		RemoveCaptures: func(workspace string, item *session.Session) error {
			return capturing.RemoveCopies(workspace, capturing.CopyOwner(item.ID, item.CreatedAt.UTC().Format(time.RFC3339Nano)))
		},
	}
}

// chatAnswer is a chats operation's answer as a reply.
func (s *Server) chatAnswer(status int, body any, err error) reply {
	var refused *chats.Refusal
	if errors.As(err, &refused) {
		return errorReply(refused.Status, refused.Message, refused.Field)
	}
	if err != nil {
		return errorReply(500, s.operationFailure("request", "Chat", "storage", err), "chats")
	}
	return jsonReply(status, body)
}

// chatOp is a chats operation as the page's and a phone's operation.
func chatOp[T any](s *Server, op func(context.Context, T, bool) (int, any, error)) func(caller, T) reply {
	return func(c caller, in T) reply { return s.chatAnswer(op(c.ctx, in, c.paired)) }
}

func (s *Server) chatSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		method(w)
		return
	}
	writeReply(w, s.chatAnswer(s.chats.Search(r.URL.Query().Get("q"), callerOf(r).paired)))
}

func (s *Server) chatTree(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		if pairedDeviceAuthenticated(r) {
			writeReply(w, s.chatAnswer(s.chats.Archived()))
		} else {
			writeReply(w, s.chatAnswer(s.chats.Tree()))
		}
		return
	}
	pageOp(w, r, chatOp(s, s.chats.Act))
}

func writePairedChatMoveError(w http.ResponseWriter, err error) {
	writeReply(w, (&Server{}).chatAnswer(0, nil, chats.MoveError(err)))
}

func (s *Server) decorateChatList(sessions map[string]projection.Snapshot) []string {
	s.decorateSchedules(sessions)
	return s.chats.Decorate(sessions)
}

func (s *Server) deleteAllChats(w http.ResponseWriter, r *http.Request) {
	pageOp(w, r, chatOp(s, s.chats.DeleteAll))
}
