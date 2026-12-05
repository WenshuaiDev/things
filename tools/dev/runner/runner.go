package runner

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type ExitError struct {
	Name string
	Code int
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("%s 退出码 %d", e.Name, e.Code)
}

func commandError(name string, err error) error {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code := exitErr.ExitCode()
		if code < 0 {
			code = 1
			if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
				code = 128 + int(status.Signal())
			}
		}
		return &ExitError{Name: name, Code: code}
	}
	return fmt.Errorf("start %s: %w", name, err)
}

func ExitCode(err error) (int, bool) {
	var exitErr *ExitError
	if errors.As(err, &exitErr) {
		return exitErr.Code, true
	}
	var child *exec.ExitError
	if errors.As(err, &child) && child.ExitCode() > 0 {
		return child.ExitCode(), true
	}
	return 0, false
}

func Run(stdout, stderr io.Writer, dir, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		return commandError(name, err)
	}
	return nil
}

type Process struct {
	Name, Dir, Command string
	Args               []string
	Interactive        bool
}

type result struct {
	name string
	err  error
}

// processLog serializes lifecycle messages with the live output of all children.
type processLog struct {
	out io.Writer
	mu  sync.Mutex
}

func (l *processLog) line(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(l.out, format+"\n", args...)
}

// A standalone Vite session needs the foreground terminal for keyboard shortcuts.
// Give it that terminal while keeping its entire npm process tree in its own group.
func foregroundTerminal() bool {
	pgrp, err := unix.IoctlGetInt(int(os.Stdin.Fd()), unix.TIOCGPGRP)
	return err == nil && pgrp == syscall.Getpgrp()
}

func restoreTerminal() error {
	// tcsetpgrp from the supervising (background) group would otherwise stop it.
	ignored := signal.Ignored(syscall.SIGTTOU)
	signal.Ignore(syscall.SIGTTOU)
	if !ignored {
		defer signal.Reset(syscall.SIGTTOU)
	}
	return unix.IoctlSetPointerInt(int(os.Stdin.Fd()), unix.TIOCSPGRP, syscall.Getpgrp())
}

func (p Process) start(log *processLog, exited chan<- result, streams *sync.WaitGroup) (*exec.Cmd, error) {
	cmd := exec.Command(p.Command, p.Args...)
	cmd.Dir = p.Dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if p.Interactive {
		cmd.Stdin = os.Stdin
		cmd.SysProcAttr.Foreground = foregroundTerminal()
		cmd.SysProcAttr.Ctty = int(os.Stdin.Fd())
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = writer, writer
	err = cmd.Start()
	writer.Close()
	if err != nil {
		reader.Close()
		if cmd.SysProcAttr.Foreground {
			err = errors.Join(err, restoreTerminal())
		}
		return nil, err
	}
	log.line("      %s 进程已启动 · PID %d", p.Name, cmd.Process.Pid)
	streams.Add(1)
	go func() {
		defer streams.Done()
		defer reader.Close()
		lines := bufio.NewReader(reader)
		for {
			line, err := lines.ReadString('\n')
			if line != "" {
				log.line("[%s] %s", p.Name, strings.TrimSuffix(line, "\n"))
			}
			if err != nil {
				return
			}
		}
	}()
	go func() { exited <- result{name: p.Name, err: cmd.Wait()} }()
	return cmd, nil
}

func Supervise(processes []Process, output io.Writer) (string, error) {
	if len(processes) == 0 {
		return "", fmt.Errorf("没有待启动的进程")
	}
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(signals)

	log := &processLog{out: output}
	exited := make(chan result, len(processes))
	var streams sync.WaitGroup
	var children []*exec.Cmd
	foreground := false
	var names []string
	var cause error
	var reason string
	for _, p := range processes {
		log.line("      启动 %s · %s %s", p.Name, p.Command, strings.Join(p.Args, " "))
		c, err := p.start(log, exited, &streams)
		if err != nil {
			cause = fmt.Errorf("启动 %s · %w", p.Name, err)
			break
		}
		foreground = foreground || c.SysProcAttr.Foreground
		children = append(children, c)
		names = append(names, p.Name)
	}
	if len(children) == 0 {
		return "", cause
	}

	pending := len(children)
	if cause == nil {
		select {
		case sig := <-signals:
			reason = "收到停止信号 " + sig.String()
		case first := <-exited:
			pending--
			reason = first.name + " 正常退出（退出码 0）"
			if first.err != nil {
				cause = commandError(first.name, first.err)
				var exit *exec.ExitError
				if foreground && errors.As(first.err, &exit) && exit.Sys().(syscall.WaitStatus).Signal() == syscall.SIGINT {
					reason, cause = "前台进程收到中断（Ctrl+C）", nil
				}
			}
		}
	}
	if foreground {
		if err := restoreTerminal(); err != nil {
			cause = errors.Join(cause, fmt.Errorf("恢复前台终端 · %w", err))
		}
	}
	stopping := reason
	if cause != nil {
		stopping = cause.Error()
	}
	log.line("      %s · 正在结束进程", stopping)
	for _, c := range children {
		_ = syscall.Kill(-c.Process.Pid, syscall.SIGTERM)
	}
	drained := make(chan struct{})
	go func() { streams.Wait(); close(drained) }()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for pending > 0 || drained != nil {
		select {
		case <-exited:
			pending--
		case <-drained:
			drained = nil
		case <-timer.C:
			log.line("      等待退出超时，强制停止")
			for _, c := range children {
				_ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
			}
		}
	}
	stopped := "已停止 " + strings.Join(names, "、")
	if cause != nil {
		return "", fmt.Errorf("%w · %s", cause, stopped)
	}
	return reason + " · " + stopped, nil
}
