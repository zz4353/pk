package sandbox

import "context"

type ExecResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
}

type Sandbox interface {
	ID() string
	Exec(ctx context.Context, command []string, workDir string) (*ExecResult, error)
	Destroy(ctx context.Context) error
}

type Manager interface {
	Get(ctx context.Context, key string, workspace string) (Sandbox, error)
	Release(ctx context.Context, key string) error
	ReleaseAll(ctx context.Context) error
	Stop()
}
