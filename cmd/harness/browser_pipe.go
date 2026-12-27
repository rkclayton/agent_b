package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// browserPipe drives the kept browser over a pipe only this process holds. The
// kept profile has website sessions in it, and a debugging port would hand them
// to every other process on the PC, another identity's included. Edge ends when
// the pipe closes.
type browserPipe struct {
	mu             sync.Mutex
	input          *os.File
	next           int
	waiting        map[int]chan pipeReply
	closed         bool
	startupFailure func() string
	stopProcess    func()
}

type pipeReply struct {
	ID     int            `json:"id"`
	Result map[string]any `json:"result"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

var errBrowserPipeClosed = errors.New("the browser closed")

func newBrowserPipe(input, output *os.File, stopProcess func()) *browserPipe {
	p := &browserPipe{input: input, waiting: map[int]chan pipeReply{}, stopProcess: stopProcess}
	go p.read(output)
	return p
}

func splitBrowserMessages(data []byte, atEOF bool) (int, []byte, error) {
	if end := bytes.IndexByte(data, 0); end >= 0 {
		return end + 1, data[:end], nil
	}
	return 0, nil, nil
}

func (p *browserPipe) read(output *os.File) {
	defer output.Close()
	scanner := bufio.NewScanner(output)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	scanner.Split(splitBrowserMessages)
	for scanner.Scan() {
		var reply pipeReply
		if json.Unmarshal(scanner.Bytes(), &reply) != nil || reply.ID == 0 {
			continue
		}
		p.mu.Lock()
		waiter := p.waiting[reply.ID]
		delete(p.waiting, reply.ID)
		p.mu.Unlock()
		if waiter != nil {
			waiter <- reply
		}
	}
	p.Close()
}

func (p *browserPipe) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}
	p.closed = true
	_ = p.input.Close()
	if p.stopProcess != nil {
		p.stopProcess()
	}
	for id, waiter := range p.waiting {
		close(waiter)
		delete(p.waiting, id)
	}
}

func (p *browserPipe) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

func (p *browserPipe) call(ctx context.Context, session, method string, params map[string]any) (map[string]any, error) {
	message := map[string]any{"method": method}
	if params != nil {
		message["params"] = params
	}
	if session != "" {
		message["sessionId"] = session
	}
	waiter := make(chan pipeReply, 1)
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, errBrowserPipeClosed
	}
	p.next++
	id := p.next
	message["id"] = id
	data, err := json.Marshal(message)
	if err == nil {
		p.waiting[id] = waiter
		if _, err = p.input.Write(append(data, 0)); err != nil {
			delete(p.waiting, id)
		}
	}
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	select {
	case reply, ok := <-waiter:
		if !ok {
			return nil, errBrowserPipeClosed
		}
		if reply.Error != nil {
			return nil, errors.New(reply.Error.Message)
		}
		return reply.Result, nil
	case <-ctx.Done():
		p.mu.Lock()
		delete(p.waiting, id)
		p.mu.Unlock()
		return nil, ctx.Err()
	}
}

// browserTab is one page of the kept browser.
type browserTab struct {
	pipe            *browserPipe
	target, session string
}

func (p *browserPipe) openTab(ctx context.Context) (*browserTab, error) {
	created, err := p.call(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"})
	if err != nil {
		return nil, err
	}
	tab := &browserTab{pipe: p, target: fmt.Sprint(created["targetId"])}
	attached, err := p.call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": tab.target, "flatten": true})
	if err != nil {
		tab.Close()
		return nil, err
	}
	tab.session = fmt.Sprint(attached["sessionId"])
	return tab, nil
}

func (t *browserTab) call(ctx context.Context, method string, params map[string]any) (map[string]any, error) {
	return t.pipe.call(ctx, t.session, method, params)
}

func (t *browserTab) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = t.pipe.call(ctx, "", "Target.closeTarget", map[string]any{"targetId": t.target})
}
