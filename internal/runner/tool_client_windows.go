//go:build windows

package runner

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"

	"harness/internal/tools"
)

type ToolClient struct {
	pipe      io.ReadWriteCloser
	decoder   *json.Decoder
	encoder   *json.Encoder
	mu        sync.Mutex
	closeOnce sync.Once
	release   []func() error
	folders   []string
	extra     map[string]func() error
	closeErr  error
}

func OpenTools(ctx context.Context, request Request) (*ToolClient, error) {
	if request.ToolSession == nil {
		return nil, errors.New("runner tool settings missing")
	}
	p := &ToolClient{}
	var err error
	defer func() {
		if err != nil {
			_ = p.Close()
		}
	}()
	grant, err := Grant(request.Directory)
	if err != nil {
		return nil, err
	}
	p.release = append(p.release, grant)
	for _, folder := range request.ToolSession.Shell.TrustedFolders {
		release, grantErr := Grant(folder.Path)
		if grantErr != nil {
			err = grantErr
			return nil, err
		}
		p.release = append(p.release, release)
	}
	p.pipe, err = connect(ctx)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = p.pipe.Close() })
	defer stop()
	p.encoder = json.NewEncoder(p.pipe)
	p.decoder = json.NewDecoder(p.pipe)
	request.Version = ProtocolVersion
	err = p.encoder.Encode(request)
	if err != nil {
		return nil, err
	}
	var reply Reply
	err = p.decoder.Decode(&reply)
	if err != nil {
		return nil, err
	}
	if reply.Version != ProtocolVersion || !reply.Started {
		err = errors.New("runner tool session protocol mismatch")
		return nil, err
	}
	return p, nil
}

func (p *ToolClient) Call(ctx context.Context, name string, args map[string]any) tools.CallOutcome {
	p.mu.Lock()
	defer p.mu.Unlock()
	fail := func(err error) tools.CallOutcome {
		return tools.CallOutcome{Content: "Contained tool: " + err.Error(), FailureClass: tools.FailureInternal}
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	stop := context.AfterFunc(ctx, func() { _ = p.pipe.Close() })
	defer stop()
	if err := p.encoder.Encode(ToolRequest{Name: name, Args: args, Folders: p.folders}); err != nil {
		return fail(err)
	}
	for {
		var reply toolReply
		if err := p.decoder.Decode(&reply); err != nil {
			return fail(err)
		}
		if reply.Version != ProtocolVersion {
			return fail(errors.New("runner tool session protocol mismatch"))
		}
		if reply.Progress != "" {
			tools.ForwardOutput(ctx, reply.Progress)
			continue
		}
		return reply.Outcome
	}
}

func (p *ToolClient) Close() error {
	p.closeOnce.Do(func() {
		if p.pipe != nil {
			_ = p.pipe.Close()
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, release := range p.extra {
			p.closeErr = errors.Join(p.closeErr, release())
		}
		for _, release := range p.release {
			p.closeErr = errors.Join(p.closeErr, release())
		}
	})
	return p.closeErr
}

func (p *ToolClient) GrantFolder(path string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, folder := range p.folders {
		if folder == path {
			return nil
		}
	}
	release, err := Grant(path)
	if err != nil {
		return err
	}
	if p.extra == nil {
		p.extra = map[string]func() error{}
	}
	p.extra[path] = release
	p.folders = append(p.folders, path)
	return nil
}

func (p *ToolClient) RevokeFolder(path string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if release := p.extra[path]; release != nil {
		if err := release(); err != nil {
			return err
		}
		delete(p.extra, path)
		for i, folder := range p.folders {
			if folder == path {
				p.folders = append(p.folders[:i], p.folders[i+1:]...)
				break
			}
		}
	}
	return nil
}
