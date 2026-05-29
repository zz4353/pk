package sandbox

import (
	"context"
	"errors"
	"strings"
)

func Hint(exitCode int, output string) string {
	lower := strings.ToLower(output)
	switch {
	case exitCode == 127 || strings.Contains(lower, "command not found"):
		return "command is missing in the sandbox image"
	case strings.Contains(lower, "permission denied") || strings.Contains(lower, "eacces"):
		return "permission denied; the workspace may be read-only or the sandbox user cannot write there"
	case strings.Contains(lower, "network is unreachable") || strings.Contains(lower, "could not resolve host") || strings.Contains(lower, "temporary failure in name resolution"):
		return "network appears disabled inside the sandbox"
	case strings.Contains(lower, "read-only file system") || strings.Contains(lower, "erofs"):
		return "the sandbox root filesystem is read-only; write under /workspace or tmpfs paths"
	case strings.Contains(lower, "no space left") || strings.Contains(lower, "cannot allocate memory") || strings.Contains(lower, "killed"):
		return "the command may have hit a sandbox resource limit"
	default:
		return ""
	}
}

func FsHint(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) {
		return "filesystem operation was canceled"
	}
	return Hint(0, err.Error())
}
