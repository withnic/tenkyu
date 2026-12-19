package uncworker

import (
	"io"
	"time"
)

// Runner starts hidden worker processes and binds them to OS job limits.
type Runner interface {
	Start(exePath string, args []string) (Process, error)
}

// Process abstracts a running worker process and its Windows Job Object handle.
type Process interface {
	PID() int
	StartedAt() time.Time
	Stdin() io.WriteCloser
	Stdout() io.ReadCloser
	AssignJob() error
	TerminateJob() error
	KillDirect() error
	Wait() error
	CloseJob() error
	Close() error
}
