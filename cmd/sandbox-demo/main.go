package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"pk/internal/sandbox"
)

func main() {
	workspace := flag.String("workspace", "./sandbox-demo-workspace", "host workspace path")
	flag.Parse()

	ctx := context.Background()
	absWorkspace, err := filepath.Abs(*workspace)
	must(err)
	must(os.MkdirAll(absWorkspace, 0o755))

	if err := sandbox.CheckDockerAvailable(ctx); err != nil {
		log.Fatal(err)
	}
	if err := sandbox.CheckDockerImageAvailable(ctx, sandbox.DefaultConfig().Image); err != nil {
		log.Fatalf("%v\nbuild it first with: docker build -t project-sandbox:bookworm-slim -f Dockerfile.sandbox .", err)
	}

	cfg := sandbox.DefaultConfig()
	mgr := sandbox.NewDockerManager(cfg)
	defer mgr.Stop()
	defer func() {
		if err := mgr.ReleaseAll(context.Background()); err != nil {
			log.Printf("cleanup failed: %v", err)
		}
	}()

	sb, err := mgr.Get(ctx, "demo-session", absWorkspace)
	must(err)

	fs := sandbox.NewFsBridgeWithConfig(sb.ID(), cfg.Workdir, cfg)
	must(fs.WriteFile(ctx, "hello.py", "print(\"hello from sandbox\")\n", false))

	res, err := sb.Exec(ctx, []string{"python3", "/workspace/hello.py"}, cfg.Workdir)
	must(err)
	fmt.Printf("python exit=%d stdout=%s stderr=%s\n", res.ExitCode, res.Stdout, res.Stderr)
	if res.ExitCode != 0 || !strings.Contains(res.Stdout, "hello from sandbox") {
		log.Fatalf("python demo failed: exit=%d stdout=%q stderr=%q", res.ExitCode, res.Stdout, res.Stderr)
	}

	must(fs.WriteFile(ctx, "data/input.txt", "one\n", false))
	must(fs.EditFile(ctx, "data/input.txt", "one", "two", false))
	content, err := fs.ReadFile(ctx, "data/input.txt")
	must(err)
	fmt.Printf("edited content=%q\n", content)
	if content != "two\n" {
		log.Fatalf("edit demo failed: got %q", content)
	}

	listing, err := fs.ListDir(ctx, ".")
	must(err)
	fmt.Println("workspace listing:")
	fmt.Println(listing)

	hostContent, err := os.ReadFile(filepath.Join(absWorkspace, "data", "input.txt"))
	must(err)
	fmt.Printf("host bind mount content=%q\n", string(hostContent))

	netRes, err := sb.Exec(ctx, []string{"curl", "-I", "https://example.com"}, cfg.Workdir)
	must(err)
	fmt.Printf("network test exit=%d stdout=%s stderr=%s\n", netRes.ExitCode, netRes.Stdout, netRes.Stderr)
	if hint := sandbox.Hint(netRes.ExitCode, netRes.Stdout+netRes.Stderr); hint != "" {
		fmt.Printf("network hint=%s\n", hint)
	}
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
