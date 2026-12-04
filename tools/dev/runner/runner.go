package runner

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

type ExitError struct {
	Name string
	Code int
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("%s exited with status %d", e.Name, e.Code)
}

func commandError(name string, err error) error {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code := exitErr.ExitCode()
		if code < 0 {
			code = 1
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
	return 0, false
}

func Run(dir, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		return commandError(name, err)
	}
	return nil
}

type Process struct {
	Name    string
	Dir     string
	Command string
	Args    []string
}

type result struct {
	index int
	err   error
}

func Supervise(processes []Process) error {
	return supervise(processes, os.Stdout)
}

func supervise(processes []Process, output io.Writer) error {
	if len(processes) == 0 {
		return fmt.Errorf("no processes to supervise")
	}
	cmds := make([]*exec.Cmd, len(processes))
	results := make(chan result, len(processes))
	var outputMu sync.Mutex
	var copyMu sync.WaitGroup
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(signals)

	for i, process := range processes {
		cmd := exec.Command(process.Command, process.Args...)
		cmd.Dir = process.Dir
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		stderr, err := cmd.StderrPipe()
		if err != nil {
			return err
		}
		if err := cmd.Start(); err != nil {
			terminateStarted(cmds[:i])
			return fmt.Errorf("start %s: %w", process.Name, err)
		}
		cmds[i] = cmd
		copyMu.Add(2)
		go copyPrefixed(stdout, process.Name, output, &outputMu, &copyMu)
		go copyPrefixed(stderr, process.Name, output, &outputMu, &copyMu)
		go func(index int, cmd *exec.Cmd) {
			results <- result{index: index, err: cmd.Wait()}
		}(i, cmd)
	}

	interrupted := false
	first := result{index: -1}
	select {
	case sig := <-signals:
		interrupted = sig == syscall.SIGINT || sig == syscall.SIGTERM
	case first = <-results:
	}

	for _, cmd := range cmds {
		terminate(cmd)
	}

	received := make([]bool, len(cmds))
	count := 0
	if first.index >= 0 {
		received[first.index] = true
		count++
	}
	timer := time.NewTimer(5 * time.Second)
	killed := false
	for count < len(cmds) {
		select {
		case r := <-results:
			if !received[r.index] {
				received[r.index] = true
				count++
			}
		case <-timer.C:
			if !killed {
				killed = true
				for _, cmd := range cmds {
					kill(cmd)
				}
			}
		}
	}
	copyMu.Wait()

	if interrupted {
		return nil
	}
	if first.index >= 0 && first.err != nil {
		return commandError(processes[first.index].Name, first.err)
	}
	return nil
}

func copyPrefixed(reader io.Reader, name string, output io.Writer, outputMu *sync.Mutex, wg *sync.WaitGroup) {
	defer wg.Done()
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	prefix := "[" + name + "] "
	for scanner.Scan() {
		outputMu.Lock()
		fmt.Fprintln(output, prefix+scanner.Text())
		outputMu.Unlock()
	}
}

func terminateStarted(cmds []*exec.Cmd) {
	for _, cmd := range cmds {
		terminate(cmd)
	}
}

func terminate(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
}

func kill(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
