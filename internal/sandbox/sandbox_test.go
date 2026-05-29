package sandbox

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSanitizeKey(t *testing.T) {
	tests := map[string]string{
		"":                 "default",
		"dev-session":      "dev-session",
		"agent:one/two v1": "agent-one-two-v1",
		"bad!*chars":       "bad--chars",
	}
	for input, want := range tests {
		if got := sanitizeKey(input); got != want {
			t.Fatalf("sanitizeKey(%q) = %q, want %q", input, got, want)
		}
	}

	long := strings.Repeat("a", 80)
	if got := sanitizeKey(long); len(got) != 50 {
		t.Fatalf("sanitizeKey(long) length = %d, want 50", len(got))
	}
}

func TestLimitedBuffer(t *testing.T) {
	lb := &limitedBuffer{max: 8}
	if _, err := lb.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if got := lb.String(); got != "hello" {
		t.Fatalf("under limit = %q", got)
	}

	lb = &limitedBuffer{max: 3}
	if _, err := lb.Write([]byte("abcdef")); err != nil {
		t.Fatal(err)
	}
	got := lb.String()
	if !strings.HasPrefix(got, "abc") || !strings.Contains(got, "[output truncated]") {
		t.Fatalf("over limit = %q", got)
	}
}

func TestResolvePath(t *testing.T) {
	b := NewFsBridge("container", "/workspace")

	tests := map[string]string{
		"":                 "/workspace",
		".":                "/workspace",
		"src/main.py":      "/workspace/src/main.py",
		"/workspace/file":  "/workspace/file",
		"nested/../file":   "/workspace/file",
	}
	for input, want := range tests {
		got, err := b.resolvePath(input)
		if err != nil {
			t.Fatalf("resolvePath(%q) unexpected error: %v", input, err)
		}
		if got != want {
			t.Fatalf("resolvePath(%q) = %q, want %q", input, got, want)
		}
	}

	for _, input := range []string{"/etc/passwd", "/workspace2/file", "../../etc/passwd"} {
		if _, err := b.resolvePath(input); err == nil {
			t.Fatalf("resolvePath(%q) expected escape error", input)
		}
	}
}

func TestApplyEdit(t *testing.T) {
	if _, err := applyEdit("abc", "x", "y", false); err == nil {
		t.Fatal("expected no match error")
	}

	got, err := applyEdit("abc", "b", "B", false)
	if err != nil {
		t.Fatal(err)
	}
	if got != "aBc" {
		t.Fatalf("single replace = %q", got)
	}

	if _, err := applyEdit("one one", "one", "two", false); err == nil {
		t.Fatal("expected multiple match error")
	}

	got, err = applyEdit("one one", "one", "two", true)
	if err != nil {
		t.Fatal(err)
	}
	if got != "two two" {
		t.Fatalf("replace all = %q", got)
	}
}

func TestSandboxCwd(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "child")

	got, err := SandboxCwd(root, root, "/workspace")
	if err != nil {
		t.Fatal(err)
	}
	if got != "/workspace" {
		t.Fatalf("root cwd = %q", got)
	}

	got, err = SandboxCwd(root, child, "/workspace")
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join("/workspace", "child") {
		t.Fatalf("child cwd = %q", got)
	}

	if _, err := SandboxCwd(root, filepath.Dir(root), "/workspace"); err == nil {
		t.Fatal("expected outside workspace error")
	}
}
