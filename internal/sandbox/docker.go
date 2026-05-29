package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const sandboxLabel = "project.sandbox=true"

type DockerSandbox struct {
	containerID string
	name        string
	key         string
	workspace   string
	config      Config
	createdAt   time.Time
	lastUsed    time.Time
}

type DockerManager struct {
	config    Config
	mu        sync.RWMutex
	sandboxes map[string]*DockerSandbox
	stopCh    chan struct{}
	stopOnce  sync.Once
}

func CheckDockerAvailable(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{.ServerVersion}}").CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker not available: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func CheckDockerImageAvailable(ctx context.Context, image string) error {
	if image == "" {
		image = DefaultConfig().Image
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, "docker", "image", "inspect", image).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker image %q not available: %w: %s", image, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func NewDockerManager(cfg Config) *DockerManager {
	m := &DockerManager{
		config:    normalizeConfig(cfg),
		sandboxes: map[string]*DockerSandbox{},
		stopCh:    make(chan struct{}),
	}
	m.startPruning()
	return m
}

func (m *DockerManager) Get(ctx context.Context, key string, workspace string) (Sandbox, error) {
	safeKey := sanitizeKey(key)

	m.mu.Lock()
	defer m.mu.Unlock()

	if existing := m.sandboxes[safeKey]; existing != nil {
		existing.lastUsed = time.Now()
		return existing, nil
	}

	cfg := m.config
	hostWorkspace := ""
	if cfg.WorkspaceAccess != AccessNone {
		if workspace == "" {
			return nil, errors.New("workspace is required when workspace access is enabled")
		}
		abs, err := filepath.Abs(workspace)
		if err != nil {
			return nil, fmt.Errorf("resolve workspace: %w", err)
		}
		hostWorkspace = filepath.Clean(abs)
	}

	sb, err := createDockerSandbox(ctx, cfg, safeKey, hostWorkspace)
	if err != nil {
		return nil, err
	}
	m.sandboxes[safeKey] = sb
	return sb, nil
}

func (m *DockerManager) Release(ctx context.Context, key string) error {
	safeKey := sanitizeKey(key)

	m.mu.Lock()
	sb := m.sandboxes[safeKey]
	delete(m.sandboxes, safeKey)
	m.mu.Unlock()

	if sb == nil {
		return nil
	}
	return sb.Destroy(ctx)
}

func (m *DockerManager) ReleaseAll(ctx context.Context) error {
	m.mu.Lock()
	sandboxes := make([]*DockerSandbox, 0, len(m.sandboxes))
	for _, sb := range m.sandboxes {
		sandboxes = append(sandboxes, sb)
	}
	m.sandboxes = map[string]*DockerSandbox{}
	m.mu.Unlock()

	var errs []error
	for _, sb := range sandboxes {
		if err := sb.Destroy(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (m *DockerManager) Stop() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
	})
}

func (m *DockerManager) startPruning() {
	interval := time.Duration(m.config.PruneIntervalMin) * time.Minute
	if interval <= 0 {
		return
	}

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				_ = m.prune(context.Background())
			case <-m.stopCh:
				return
			}
		}
	}()
}

func (m *DockerManager) prune(ctx context.Context) error {
	now := time.Now()
	var expired []string

	m.mu.RLock()
	for key, sb := range m.sandboxes {
		idleExpired := m.config.IdleHours > 0 && now.Sub(sb.lastUsed) > time.Duration(m.config.IdleHours)*time.Hour
		ageExpired := m.config.MaxAgeDays > 0 && now.Sub(sb.createdAt) > time.Duration(m.config.MaxAgeDays)*24*time.Hour
		if idleExpired || ageExpired {
			expired = append(expired, key)
		}
	}
	m.mu.RUnlock()

	var errs []error
	for _, key := range expired {
		if err := m.Release(ctx, key); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func createDockerSandbox(ctx context.Context, cfg Config, key string, workspace string) (*DockerSandbox, error) {
	now := time.Now()
	name := cfg.ContainerPrefix + key

	args := []string{"run", "-d", "--name", name, "--label", sandboxLabel, "--label", "project.sandbox.key=" + key}
	if cfg.ReadOnlyRoot {
		args = append(args, "--read-only")
	}
	for _, tmpfs := range cfg.Tmpfs {
		if tmpfs == "" {
			continue
		}
		opts := tmpfs + ":noexec,nosuid,nodev"
		if cfg.TmpfsSizeMB > 0 {
			opts += ",size=" + strconv.Itoa(cfg.TmpfsSizeMB) + "m"
		}
		args = append(args, "--tmpfs", opts)
	}
	for _, capDrop := range cfg.CapDrop {
		if capDrop != "" {
			args = append(args, "--cap-drop", capDrop)
		}
	}
	args = append(args, "--security-opt", "no-new-privileges")
	if cfg.MemoryMB > 0 {
		args = append(args, "--memory", strconv.Itoa(cfg.MemoryMB)+"m")
	}
	if cfg.CPUs > 0 {
		args = append(args, "--cpus", strconv.FormatFloat(cfg.CPUs, 'f', -1, 64))
	}
	if cfg.PidsLimit > 0 {
		args = append(args, "--pids-limit", strconv.Itoa(cfg.PidsLimit))
	}
	if !cfg.NetworkEnabled {
		args = append(args, "--network", "none")
	}
	if cfg.User != "" {
		args = append(args, "--user", cfg.User)
	}
	if cfg.WorkspaceAccess != AccessNone {
		mode := "rw"
		if cfg.WorkspaceAccess == AccessRO {
			mode = "ro"
		}
		args = append(args, "-v", workspace+":"+cfg.Workdir+":"+mode)
	}
	args = append(args, "-w", cfg.Workdir, cfg.Image, "sleep", "infinity")

	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(runCtx, "docker", args...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("docker run sandbox: %w: %s", err, strings.TrimSpace(string(out)))
	}

	return &DockerSandbox{
		containerID: strings.TrimSpace(string(out)),
		name:        name,
		key:         key,
		workspace:   workspace,
		config:      cfg,
		createdAt:   now,
		lastUsed:    now,
	}, nil
}

func (s *DockerSandbox) ID() string {
	return s.containerID
}

func (s *DockerSandbox) Exec(ctx context.Context, command []string, workDir string) (*ExecResult, error) {
	if len(command) == 0 {
		return nil, errors.New("command is required")
	}

	timeout := time.Duration(s.config.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	args := []string{"exec"}
	if workDir != "" {
		args = append(args, "-w", workDir)
	}
	args = append(args, s.containerID)
	args = append(args, command...)

	cmd := exec.CommandContext(execCtx, "docker", args...)
	stdout := &limitedBuffer{max: s.config.MaxOutputBytes}
	stderr := &limitedBuffer{max: s.config.MaxOutputBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	exitCode := 0
	err := cmd.Run()
	if err != nil {
		if execCtx.Err() != nil {
			return &ExecResult{ExitCode: -1, Stdout: stdout.String(), Stderr: stderr.String()}, fmt.Errorf("docker exec timed out after %s", timeout)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return nil, fmt.Errorf("docker exec: %w", err)
		}
	}

	s.lastUsed = time.Now()
	return &ExecResult{
		ExitCode: exitCode,
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
	}, nil
}

func (s *DockerSandbox) Destroy(ctx context.Context) error {
	if s.containerID == "" {
		return nil
	}
	destroyCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	out, err := exec.CommandContext(destroyCtx, "docker", "rm", "-f", s.containerID).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker rm sandbox %s: %w: %s", s.containerID, err, strings.TrimSpace(string(out)))
	}
	s.containerID = ""
	return nil
}

type limitedBuffer struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (lb *limitedBuffer) Write(p []byte) (int, error) {
	if lb.max <= 0 {
		lb.max = 1 << 20
	}
	if lb.truncated {
		return len(p), nil
	}

	remaining := lb.max - lb.buf.Len()
	if remaining <= 0 {
		lb.truncated = true
		return len(p), nil
	}
	if len(p) > remaining {
		_, _ = lb.buf.Write(p[:remaining])
		lb.truncated = true
		return len(p), nil
	}
	return lb.buf.Write(p)
}

func (lb *limitedBuffer) String() string {
	s := lb.buf.String()
	if lb.truncated {
		s += "\n...[output truncated]"
	}
	return s
}

func sanitizeKey(key string) string {
	safe := strings.NewReplacer(
		":", "-",
		"/", "-",
		" ", "-",
		".", "-",
	).Replace(key)

	var b strings.Builder
	for _, r := range safe {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r)
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '_' || r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}

	safe = b.String()
	if len(safe) > 50 {
		safe = safe[:50]
	}
	if safe == "" {
		return "default"
	}
	return safe
}
