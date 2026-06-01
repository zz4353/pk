//go:build integration

package sandbox

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func requireDockerSandbox(t *testing.T, cfg Config) (*DockerManager, Sandbox, string) {
	t.Helper()

	ctx := context.Background()
	if err := CheckDockerAvailable(ctx); err != nil {
		t.Skipf("docker unavailable: %v", err)
	}
	if err := CheckDockerImageAvailable(ctx, cfg.Image); err != nil {
		t.Skipf("sandbox image unavailable: %v", err)
	}

	workspace := filepath.Join(".sandbox-integration-workspaces", sanitizeKey(t.Name()))
	if err := os.RemoveAll(workspace); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg.ContainerPrefix = "project-sbx-test-"
	cfg.PruneIntervalMin = -1
	mgr := NewDockerManager(cfg)
	t.Cleanup(func() {
		_ = mgr.ReleaseAll(context.Background())
		mgr.Stop()
		_ = os.RemoveAll(workspace)
	})

	sb, err := mgr.Get(ctx, t.Name(), workspace)
	if err != nil {
		t.Fatalf("get sandbox: %v", err)
	}
	return mgr, sb, workspace
}

func TestSandboxExecPython(t *testing.T) {
	cfg := DefaultConfig()
	_, sb, _ := requireDockerSandbox(t, cfg)

	res, err := sb.Exec(context.Background(), []string{"python3", "-c", "print(40 + 2)"}, cfg.Workdir)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode != 0 || strings.TrimSpace(res.Stdout) != "42" {
		t.Fatalf("exit=%d stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
	}
}

func TestSandboxFileWriteReadEdit(t *testing.T) {
	cfg := DefaultConfig()
	_, sb, workspace := requireDockerSandbox(t, cfg)
	fs := NewFsBridgeWithConfig(sb.ID(), cfg.Workdir, cfg)

	if err := fs.WriteFile(context.Background(), "data/input.txt", "one\n", false); err != nil {
		t.Fatal(err)
	}
	if err := fs.EditFile(context.Background(), "data/input.txt", "one", "two", false); err != nil {
		t.Fatal(err)
	}
	content, err := fs.ReadFile(context.Background(), "data/input.txt")
	if err != nil {
		t.Fatal(err)
	}
	if content != "two\n" {
		t.Fatalf("container content = %q", content)
	}

	hostContent, err := os.ReadFile(filepath.Join(workspace, "data", "input.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(hostContent) != "two\n" {
		t.Fatalf("host content = %q", string(hostContent))
	}
}

func TestSandboxWorkspaceReadOnly(t *testing.T) {
	cfg := DefaultConfig()
	cfg.WorkspaceAccess = AccessRO
	_, sb, _ := requireDockerSandbox(t, cfg)
	fs := NewFsBridgeWithConfig(sb.ID(), cfg.Workdir, cfg)

	if err := fs.WriteFile(context.Background(), "blocked.txt", "nope", false); err == nil {
		t.Fatal("expected write to read-only workspace to fail")
	}
}

func TestSandboxNetworkDisabled(t *testing.T) {
	cfg := DefaultConfig()
	cfg.NetworkEnabled = false
	_, sb, _ := requireDockerSandbox(t, cfg)

	res, err := sb.Exec(context.Background(), []string{"curl", "-I", "https://example.com"}, cfg.Workdir)
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode == 0 {
		t.Fatalf("expected network command to fail, stdout=%q stderr=%q", res.Stdout, res.Stderr)
	}
}

func TestSandboxOutputLimit(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxOutputBytes = 1024
	_, sb, _ := requireDockerSandbox(t, cfg)

	res, err := sb.Exec(context.Background(), []string{"python3", "-c", "print('x' * 5000)"}, cfg.Workdir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Stdout, "[output truncated]") {
		t.Fatalf("expected truncated stdout, got %d bytes", len(res.Stdout))
	}
}
