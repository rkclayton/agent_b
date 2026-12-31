package broker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
)

// InstallSocket shares one authenticated agent connection. Each Noise client
// still has its own peer keys, counters, direct route and delivery queue.
type InstallSocket struct {
	conn    Transport
	ready   Status
	auth    string
	mu      sync.Mutex
	lanes   map[string]*installLane
	phone   string
	done    chan struct{}
	changed func()
}

type installLane struct {
	socket *InstallSocket
	id     string
	inbox  chan []byte
	done   chan struct{}
}

func OpenInstallSocket(ctx context.Context, identity Identity, dial Dialer, changed func()) (*InstallSocket, error) {
	conn, err := dial(ctx)
	if err != nil {
		return nil, err
	}
	agent := NewClient(identity, Pairing{}, nil, nil)
	if err = agent.authenticate(ctx, conn); err != nil {
		_ = conn.Close(1000, "done")
		return nil, err
	}
	return &InstallSocket{conn: conn, ready: agent.Status(), auth: agent.authConnectionID, lanes: make(map[string]*installLane), done: make(chan struct{}), changed: changed}, nil
}

func (s *InstallSocket) Done() <-chan struct{} { return s.done }

func (s *InstallSocket) Lane(pair []byte, phone bool) (Transport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.done:
		return nil, io.EOF
	default:
	}
	id := hexID(pair)
	if len(pair) != 16 || s.lanes[id] != nil || len(s.lanes) >= 16 {
		return nil, errors.New("broker: install lane unavailable")
	}
	lane := &installLane{socket: s, id: id, inbox: make(chan []byte, 32), done: make(chan struct{})}
	s.lanes[id] = lane
	if phone {
		s.phone = id
	}
	return lane, nil
}

func (s *InstallSocket) Serve(ctx context.Context) error {
	defer close(s.done)
	defer s.conn.Close(1000, "done")
	for {
		raw, err := s.conn.Receive(ctx)
		if err != nil {
			return err
		}
		f, err := Decode(raw)
		if err != nil {
			return err
		}
		switch f.Type {
		case FramePing:
			pong, err := Encode(FramePong, json.RawMessage(f.Payload))
			if err != nil {
				return err
			}
			if err = s.conn.Send(pong); err != nil {
				return err
			}
			continue
		case FrameAccountChanged:
			if s.changed != nil {
				s.changed()
			}
			continue
		}
		var tag struct {
			Pair  string `json:"pairing_id"`
			Fatal bool   `json:"fatal"`
		}
		if err = json.Unmarshal(f.Payload, &tag); err != nil {
			return err
		}
		if f.Type == FrameError && tag.Fatal {
			return errors.New("broker: install connection ended")
		}
		s.mu.Lock()
		if tag.Pair == "" {
			tag.Pair = s.phone
		}
		lane := s.lanes[tag.Pair]
		s.mu.Unlock()
		if lane == nil {
			continue
		}
		select {
		case lane.inbox <- raw:
		case <-lane.done:
		case <-ctx.Done():
			return ctx.Err()
		default:
			_ = lane.Close(1000, "backlog")
		}
	}
}

func (l *installLane) Send(raw []byte) error {
	select {
	case <-l.done:
		return io.EOF
	case <-l.socket.done:
		return io.EOF
	default:
		return l.socket.conn.Send(raw)
	}
}
func (l *installLane) Receive(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-l.done:
		return nil, io.EOF
	case <-l.socket.done:
		return nil, io.EOF
	case raw := <-l.inbox:
		return raw, nil
	}
}
func (l *installLane) Close(int, string) error {
	s := l.socket
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lanes[l.id] == l {
		delete(s.lanes, l.id)
		if s.phone == l.id {
			s.phone = ""
		}
		close(l.done)
	}
	return nil
}
func (l *installLane) WaitBacklog(frames, size int) error {
	if w, ok := l.socket.conn.(backlogged); ok {
		return w.WaitBacklog(frames, size)
	}
	return nil
}
