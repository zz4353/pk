package sandbox

import (
	"fmt"
	"path/filepath"
	"strings"
)

func SandboxCwd(hostWorkspaceRoot, hostCwd, containerRoot string) (string, error) {
	if containerRoot == "" {
		containerRoot = DefaultConfig().Workdir
	}

	root, err := filepath.Abs(hostWorkspaceRoot)
	if err != nil {
		return "", err
	}
	cwd, err := filepath.Abs(hostCwd)
	if err != nil {
		return "", err
	}

	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(cwd))
	if err != nil {
		return "", err
	}
	cleanRel := filepath.Clean(rel)
	if cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("cwd %q is outside workspace %q", hostCwd, hostWorkspaceRoot)
	}
	if cleanRel == "." {
		return containerRoot, nil
	}
	return filepath.Join(containerRoot, cleanRel), nil
}
