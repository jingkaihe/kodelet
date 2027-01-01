package webplugins

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/jingkaihe/kodelet/pkg/osutil"
	"github.com/jingkaihe/kodelet/pkg/pluginrpc"
	"github.com/pkg/errors"
)

type serviceProcess struct {
	digest  string
	stdin   *os.File
	replies chan []byte
	stop    func()
	exited  atomic.Bool
}

func startService(config ServiceConfig, name, digest, script, dir string) (*serviceProcess, error) {
	cmd := exec.Command(config.Command, config.Args...)
	for i, arg := range config.Args {
		if arg == serverScript {
			cmd.Args[i+1] = script
		}
	}
	cmd.Env = append(os.Environ(), "KODELET_PLUGIN_NAME="+name, "KODELET_PLUGIN_DATA_DIR="+dir)
	osutil.SetProcessGroup(cmd)

	// Own both pipes so Wait never closes a descriptor underneath the reader.
	in, stdin, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer in.Close()
	stdout, out, err := os.Pipe()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	defer out.Close()
	cmd.Stdin, cmd.Stdout = in, out
	if err := cmd.Start(); err != nil {
		stdin.Close()
		stdout.Close()
		return nil, errors.Wrap(err, "starting web plugin service")
	}
	p := &serviceProcess{digest: digest, stdin: stdin, replies: make(chan []byte, pluginrpc.RunnerConcurrency)}
	p.stop = sync.OnceFunc(func() {
		p.exited.Store(true)
		// Signal exactly once, before reaping the leader can free its PID
		// for an unrelated group. Closing both ends also breaks stalled I/O.
		if err := osutil.ForceKillProcessGroup(cmd); err != nil {
			_ = cmd.Process.Kill()
		}
		stdin.Close()
		stdout.Close()
		_ = cmd.Wait()
	})
	go p.readReplies(stdout)
	return p, nil
}

// Keep reading between requests so a child that exits while idle is reaped.
func (p *serviceProcess) readReplies(stdout *os.File) {
	defer close(p.replies)
	defer p.stop()
	lines := bufio.NewScanner(stdout)
	lines.Buffer(nil, maxServiceMessage+1)
	lines.Split(func(data []byte, _ bool) (int, []byte, error) {
		// EOF must not complete an unterminated response.
		return bufio.ScanLines(data, false)
	})
	for lines.Scan() {
		select {
		case p.replies <- bytes.Clone(lines.Bytes()):
		default:
			// A service must read replies before exceeding its window.
			return
		}
	}
}

func (p *serviceProcess) write(request []byte) error {
	_, err := p.stdin.Write(append(request, '\n'))
	return errors.Wrap(err, "writing web plugin service request")
}

// One reader admits calls in sequence and one writer returns results as they
// finish. Never release the service gate while any callback still has access.
func (p *serviceProcess) call(ctx context.Context, request []byte, session *serviceSession) (json.RawMessage, error) {
	// Install cancellation before writing: the child may never read stdin.
	detach := context.AfterFunc(ctx, p.stop)
	defer detach()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := p.write(request); err != nil {
		return nil, err
	}
	type completion struct {
		worker int
		data   []byte
		err    error
	}
	var busy [pluginrpc.RunnerConcurrency]bool
	done := make(chan completion, len(busy))
	var workers sync.WaitGroup
	defer workers.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case data, ok := <-p.replies:
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !ok {
				return nil, errors.New("web plugin service closed or exceeded the response limit")
			}
			reply, err := session.parse(data)
			if err != nil {
				return nil, err
			}
			if reply.ID == session.id {
				if slices.Contains(busy[:], true) {
					return nil, errors.New("service returned with pending runner calls")
				}
				return reply.result()
			}
			worker := slices.Index(busy[:], false)
			if worker < 0 {
				return nil, errors.New("service exceeded runner concurrency")
			}
			busy[worker] = true
			workers.Go(func() {
				data, err := session.answer(ctx, worker, reply)
				done <- completion{worker, data, err}
			})
		case answer := <-done:
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if answer.err != nil {
				return nil, answer.err
			}
			if err := p.write(answer.data); err != nil {
				return nil, err
			}
			busy[answer.worker] = false
		}
	}
}
