package webplugins

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"

	"github.com/jingkaihe/kodelet/pkg/osutil"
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
	p := &serviceProcess{digest: digest, stdin: stdin, replies: make(chan []byte, 1)}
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
		// Unlike ScanLines, never accept an unterminated response at EOF.
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			return i + 1, data[:i], nil
		}
		return 0, nil, nil
	})
	for lines.Scan() {
		select {
		case p.replies <- bytes.Clone(lines.Bytes()):
		default:
			// More than one pending reply violates the single-call protocol.
			return
		}
	}
}

func (p *serviceProcess) exchange(ctx context.Context, request []byte) ([]byte, error) {
	// Install cancellation before writing: the child may never read stdin.
	detach := context.AfterFunc(ctx, p.stop)
	defer detach()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := p.stdin.Write(append(request, '\n')); err != nil {
		return nil, errors.Wrap(err, "writing web plugin service request")
	}
	reply, ok := <-p.replies
	if !ok {
		return nil, errors.New("web plugin service closed or exceeded the response limit")
	}
	return reply, nil
}
