package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"strings"
)

type FsBridge struct {
	containerID string
	workdir     string
	maxOutput   int
}

func NewFsBridge(containerID, workdir string) *FsBridge {
	return NewFsBridgeWithConfig(containerID, workdir, DefaultConfig())
}

func NewFsBridgeWithConfig(containerID, workdir string, cfg Config) *FsBridge {
	if workdir == "" {
		workdir = DefaultConfig().Workdir
	}
	maxOutput := cfg.MaxOutputBytes
	if maxOutput <= 0 {
		maxOutput = DefaultConfig().MaxOutputBytes
	}
	return &FsBridge{containerID: containerID, workdir: path.Clean(workdir), maxOutput: maxOutput}
}

func (b *FsBridge) ReadFile(ctx context.Context, filePath string) (string, error) {
	resolved, err := b.resolvePath(filePath)
	if err != nil {
		return "", err
	}

	stdout, stderr, code, err := b.dockerExec(ctx, nil, "cat", "--", resolved)
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", fmt.Errorf("read file %s: exit %d: %s", resolved, code, strings.TrimSpace(stderr))
	}
	return stdout, nil
}

func (b *FsBridge) WriteFile(ctx context.Context, filePath, content string, appendMode bool) error {
	resolved, err := b.resolvePath(filePath)
	if err != nil {
		return err
	}

	parent := path.Dir(resolved)
	_, stderr, code, err := b.dockerExec(ctx, nil, "mkdir", "-p", "--", parent)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("create parent dir %s: exit %d: %s", parent, code, strings.TrimSpace(stderr))
	}

	script := "cat > \"$1\""
	if appendMode {
		script = "cat >> \"$1\""
	}
	_, stderr, code, err = b.dockerExec(ctx, []byte(content), "sh", "-c", script, "sh", resolved)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("write file %s: exit %d: %s", resolved, code, strings.TrimSpace(stderr))
	}
	return nil
}

func (b *FsBridge) ListDir(ctx context.Context, dirPath string) (string, error) {
	resolved, err := b.resolvePath(dirPath)
	if err != nil {
		return "", err
	}

	stdout, stderr, code, err := b.dockerExec(ctx, nil, "ls", "-la", "--", resolved)
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", fmt.Errorf("list dir %s: exit %d: %s", resolved, code, strings.TrimSpace(stderr))
	}
	return stdout, nil
}

func (b *FsBridge) EditFile(ctx context.Context, filePath, oldString, newString string, replaceAll bool) error {
	content, err := b.ReadFile(ctx, filePath)
	if err != nil {
		return err
	}

	updated, err := applyEdit(content, oldString, newString, replaceAll)
	if err != nil {
		return err
	}
	return b.WriteFile(ctx, filePath, updated, false)
}

func (b *FsBridge) resolvePath(filePath string) (string, error) {
	if b.workdir == "" {
		return "", errors.New("sandbox workdir is required")
	}
	if filePath == "" || filePath == "." {
		return b.workdir, nil
	}
	if path.IsAbs(filePath) {
		cleaned := path.Clean(filePath)
		if cleaned == b.workdir || strings.HasPrefix(cleaned, b.workdir+"/") {
			return cleaned, nil
		}
		return "", fmt.Errorf("path escapes sandbox workdir: %s", filePath)
	}
	resolved := path.Clean(path.Join(b.workdir, filePath))
	if resolved == b.workdir || strings.HasPrefix(resolved, b.workdir+"/") {
		return resolved, nil
	}
	return "", fmt.Errorf("path escapes sandbox workdir: %s", filePath)
}

func (b *FsBridge) dockerExec(ctx context.Context, input []byte, args ...string) (string, string, int, error) {
	if b.containerID == "" {
		return "", "", 0, errors.New("container ID is required")
	}

	dockerArgs := []string{"exec"}
	if input != nil {
		dockerArgs = append(dockerArgs, "-i")
	}
	dockerArgs = append(dockerArgs, b.containerID)
	dockerArgs = append(dockerArgs, args...)

	cmd := exec.CommandContext(ctx, "docker", dockerArgs...)
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	stdout := &limitedBuffer{max: b.maxOutput}
	stderr := &limitedBuffer{max: b.maxOutput}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	exitCode := 0
	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return stdout.String(), stderr.String(), exitCode, fmt.Errorf("docker exec filesystem command: %w", err)
		}
	}
	return stdout.String(), stderr.String(), exitCode, nil
}

func applyEdit(content, oldStr, newStr string, replaceAll bool) (string, error) {
	if oldStr == "" {
		return "", errors.New("old_string is required")
	}
	count := strings.Count(content, oldStr)
	if count == 0 {
		return "", errors.New("old_string not found")
	}
	if !replaceAll && count > 1 {
		return "", fmt.Errorf("old_string found %d times; set replaceAll=true or use a more specific old_string", count)
	}
	if replaceAll {
		return strings.ReplaceAll(content, oldStr, newStr), nil
	}
	return strings.Replace(content, oldStr, newStr, 1), nil
}
