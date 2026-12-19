//go:build windows

package uncworker

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type osRunner struct {
	clock Clock
}

// NewOSRunner returns a Windows Runner that starts hidden worker processes in a kill-on-close Job Object.
func NewOSRunner(clock Clock) Runner {
	if clock == nil {
		clock = RealClock{}
	}
	return &osRunner{clock: clock}
}

func (r *osRunner) Start(exePath string, args []string) (Process, error) {
	resolvedExe, err := resolveExePath(exePath)
	if err != nil {
		return nil, err
	}
	// Create a non-inheritable Job Object so the child cannot hold or duplicate the handle.
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("create job object: %w", err)
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("configure kill-on-close job object: %w", err)
	}

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("create stdin pipe: %w", err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("create stdout pipe: %w", err)
	}

	cmd := exec.Command(resolvedExe, args...)
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}

	startedAt := r.clock.Now()
	if err := cmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("start worker %q: %w", resolvedExe, err)
	}
	// Close child-side pipe ends in the parent so EOF propagates when the child exits.
	_ = stdinR.Close()
	_ = stdoutW.Close()

	return &osProcess{
		cmd:       cmd,
		pid:       cmd.Process.Pid,
		startedAt: startedAt,
		stdin:     stdinW,
		stdout:    stdoutR,
		job:       job,
	}, nil
}

func resolveExePath(exePath string) (string, error) {
	if exePath == "" {
		current, err := os.Executable()
		if err != nil {
			return "", fmt.Errorf("resolve executable: %w", err)
		}
		exePath = current
	}
	abs, err := filepath.Abs(exePath)
	if err != nil {
		return "", fmt.Errorf("absolute executable path: %w", err)
	}
	return abs, nil
}

type osProcess struct {
	cmd       *exec.Cmd
	pid       int
	startedAt time.Time
	stdin     *os.File
	stdout    *os.File

	mu        sync.Mutex
	job       windows.Handle
	waitOnce  sync.Once
	waitErr   error
	closeOnce sync.Once
}

func (p *osProcess) PID() int {
	return p.pid
}

func (p *osProcess) StartedAt() time.Time {
	return p.startedAt
}

func (p *osProcess) Stdin() io.WriteCloser {
	return p.stdin
}

func (p *osProcess) Stdout() io.ReadCloser {
	return p.stdout
}

func (p *osProcess) AssignJob() error {
	p.mu.Lock()
	job := p.job
	p.mu.Unlock()
	if job == 0 {
		return fmt.Errorf("%w: job handle closed", ErrJobAssignFailed)
	}
	procHandle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(p.pid))
	if err != nil {
		return fmt.Errorf("%w: open process %d: %v", ErrJobAssignFailed, p.pid, err)
	}
	defer func() { _ = windows.CloseHandle(procHandle) }()
	if err := windows.AssignProcessToJobObject(job, procHandle); err != nil {
		return fmt.Errorf("%w: assign process %d: %v", ErrJobAssignFailed, p.pid, err)
	}
	return nil
}

func (p *osProcess) TerminateJob() error {
	p.mu.Lock()
	job := p.job
	p.mu.Unlock()
	if job == 0 {
		return nil
	}
	return windows.TerminateJobObject(job, 1)
}

func (p *osProcess) KillDirect() error {
	if p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Kill()
}

func (p *osProcess) Wait() error {
	p.waitOnce.Do(func() {
		p.waitErr = p.cmd.Wait()
	})
	return p.waitErr
}

func (p *osProcess) CloseJob() error {
	p.mu.Lock()
	job := p.job
	p.job = 0
	p.mu.Unlock()
	if job == 0 {
		return nil
	}
	return windows.CloseHandle(job)
}

func (p *osProcess) Close() error {
	var firstErr error
	p.closeOnce.Do(func() {
		if p.stdin != nil {
			if err := p.stdin.Close(); err != nil && !isClosedErr(err) {
				firstErr = err
			}
		}
		if p.stdout != nil {
			if err := p.stdout.Close(); err != nil && !isClosedErr(err) && firstErr == nil {
				firstErr = err
			}
		}
		if err := p.CloseJob(); err != nil && firstErr == nil {
			firstErr = err
		}
	})
	return firstErr
}

func isClosedErr(err error) bool {
	return errors.Is(err, os.ErrClosed)
}
