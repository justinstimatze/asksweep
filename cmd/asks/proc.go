package main

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
)

// proc is a program asks is about to run. Its Output, CombinedOutput and Run
// stand in for exec.Cmd's and survive a closing terminal.
type proc struct {
	*exec.Cmd
	ctx context.Context
}

func child(name string, args ...string) *proc { return childCtx(context.Background(), name, args...) }

func childCtx(ctx context.Context, name string, args ...string) *proc {
	return &proc{exec.CommandContext(ctx, name, args...), ctx}
}

func (p *proc) Output() ([]byte, error)         { return p.start((*exec.Cmd).Output) }
func (p *proc) CombinedOutput() ([]byte, error) { return p.start((*exec.Cmd).CombinedOutput) }
func (p *proc) Run() error {
	_, err := p.start(func(c *exec.Cmd) ([]byte, error) { return nil, c.Run() })
	return err
}

// start runs the program, in a session of its own when apart is set. The
// child joins that session just after the fork, so a hangup sent to the
// terminal's processes in between still kills it. It dies before the program
// starts, having done nothing, so it is safe to start it again.
func (p *proc) start(run func(*exec.Cmd) ([]byte, error)) ([]byte, error) {
	for try := 0; ; try++ {
		c := exec.CommandContext(p.ctx, p.Args[0], p.Args[1:]...)
		c.Env, c.Dir, c.WaitDelay = p.Env, p.Dir, p.WaitDelay
		c.Stdin, c.Stdout, c.Stderr = p.Stdin, p.Stdout, p.Stderr
		if apart {
			c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		}
		out, err := run(c)
		var exit *exec.ExitError
		if !apart || try == 3 || !errors.As(err, &exit) {
			return out, err
		}
		if ws, ok := exit.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGHUP {
			return out, err
		}
	}
}
