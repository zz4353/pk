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
	mu          sync.Mutex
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
	cfg := m.config
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	safeKey := m.sandboxKey(key)

	m.mu.Lock()
	defer m.mu.Unlock()

	if existing := m.sandboxes[safeKey]; existing != nil {
		existing.touch()
		return existing, nil
	}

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
	safeKey := m.sandboxKey(key)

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
		idleExpired := m.config.IdleHours > 0 && now.Sub(sb.lastUsedAt()) > time.Duration(m.config.IdleHours)*time.Hour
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

func (m *DockerManager) sandboxKey(key string) string {
	if m.config.Scope == ScopeShared {
		return sanitizeKey(string(ScopeShared))
	}
	return sanitizeKey(key)
}

func runDockerContainer(ctx context.Context, args []string) ([]byte, error) {
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return exec.CommandContext(runCtx, "docker", args...).CombinedOutput()
}

func isContainerNameConflict(out []byte) bool {
	text := strings.ToLower(string(out))
	return strings.Contains(text, "container name") && strings.Contains(text, "already in use")
}

func removeExistingSandboxContainer(ctx context.Context, name, key string) error {
	inspectCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	format := `{{ index .Config.Labels "project.sandbox" }}
{{ index .Config.Labels "project.sandbox.key" }}`
	out, err := exec.CommandContext(inspectCtx, "docker", "inspect", "--format", format, name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("inspect existing container %s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}

	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 2 || lines[0] != "true" || lines[1] != key {
		return fmt.Errorf("container %s already exists but is not this sandbox key", name)
	}

	rmCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err = exec.CommandContext(rmCtx, "docker", "rm", "-f", name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("remove existing container %s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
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

	out, err := runDockerContainer(ctx, args)
	if err != nil && isContainerNameConflict(out) {
		if removeErr := removeExistingSandboxContainer(ctx, name, key); removeErr != nil {
			return nil, fmt.Errorf("docker run sandbox: %w: %s; cleanup existing sandbox container: %v", err, strings.TrimSpace(string(out)), removeErr)
		}
		out, err = runDockerContainer(ctx, args)
	}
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
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.containerID
}

func (s *DockerSandbox) touch() {
	s.mu.Lock()
	s.lastUsed = time.Now()
	s.mu.Unlock()
}

func (s *DockerSandbox) lastUsedAt() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastUsed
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

	containerID := s.ID()
	if containerID == "" {
		return nil, errors.New("sandbox container is destroyed")
	}

	args := []string{"exec"}
	if workDir != "" {
		args = append(args, "-w", workDir)
	}
	args = append(args, containerID)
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

	s.touch()
	return &ExecResult{
		ExitCode: exitCode,
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
	}, nil
}

func (s *DockerSandbox) Destroy(ctx context.Context) error {
	containerID := s.ID()
	if containerID == "" {
		return nil
	}
	destroyCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	out, err := exec.CommandContext(destroyCtx, "docker", "rm", "-f", containerID).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker rm sandbox %s: %w: %s", containerID, err, strings.TrimSpace(string(out)))
	}
	s.mu.Lock()
	if s.containerID == containerID {
		s.containerID = ""
	}
	s.mu.Unlock()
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
