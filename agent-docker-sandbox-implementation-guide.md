# Docker Sandbox Implementation Brief

Tai lieu nay la brief de giao cho coding agent implement module sandbox Docker trong mot project Go moi. Muc tieu truoc mat: sandbox chay duoc Python va sua file an toan trong workspace, ke thua cac diem tot tu GoClaw, nhung chua can xay agent loop, UI, hay tool system day du.

## Muc Tieu

Implement mot module sandbox bang Docker cho backend Go.

Sandbox can lam duoc cac viec toi thieu:

- Tao container sandbox tu image rieng co san `python3`, `pip`, `bash`, `git`, `curl`, `jq`, `ripgrep`.
- Mount workspace cua host vao container tai `/workspace`.
- Chay command trong container, vi du `python3 script.py`.
- Doc file trong container.
- Ghi file trong container.
- Edit file bang replace text co ban.
- List file trong container.
- Gioi han tai nguyen: memory, CPU, PID, timeout, output size.
- Mac dinh tat network.
- Mac dinh root filesystem read-only.
- Dung Docker CLI truoc mat, theo huong thuc dung giong GoClaw: Go process goi `docker run`, `docker exec`, `docker rm`.

Khong can lam trong phase nay:

- Khong can agent loop.
- Khong can LLM tool registry.
- Khong can UI cau hinh.
- Khong can approval workflow.
- Khong can multi-tenant/per-agent config phuc tap.
- Khong can browser automation.
- Khong can database.

Thanh pham can co: mot sandbox package doc lap, mot Dockerfile sandbox, va mot so ham/demo test de chung minh sandbox hoat dong.

## Huong Trien Khai Chinh

Dung Docker-out-of-Docker theo huong thuc dung:

- App Go chay tren host thi goi Docker daemon cua host binh thuong.
- Neu app Go chay trong Docker, mount Docker socket `/var/run/docker.sock` vao app container.
- Sandbox container la sibling container, duoc app Go tao bang Docker CLI.

Luu y bao mat: mount Docker socket co quyen rat lon. Chap nhan cho phase dau de chay duoc nhanh, nhung can ghi ro warning trong docs/code comments.

## Cau Truc File De Xuat

Neu project chua co structure, tao cac file sau:

```text
.
├── Dockerfile.sandbox
├── docker-compose.sandbox.yml              # optional, neu app chay bang compose
├── internal/
│   └── sandbox/
│       ├── config.go                       # Config, default, enum mode/access/scope
│       ├── manager.go                      # Manager interface + DockerManager
│       ├── docker.go                       # Tao container, exec, destroy, prune
│       ├── fsbridge.go                     # read/write/list/stat/edit file qua docker exec
│       ├── paths.go                        # map cwd/path vao /workspace
│       ├── errors.go                       # hint/error classification
│       └── sandbox_test.go                 # unit tests
└── cmd/
    └── sandbox-demo/
        └── main.go                         # demo CLI de verify sandbox
```

Neu project da co layout khac, van giu y tuong tach module: `internal/sandbox` nen khong phu thuoc agent/tool/LLM.

## Dockerfile.sandbox

Tao image sandbox toi thieu:

```dockerfile
FROM debian:bookworm-slim

ENV DEBIAN_FRONTEND=noninteractive

RUN apt-get update \
  && apt-get install -y --no-install-recommends \
    bash \
    ca-certificates \
    curl \
    git \
    jq \
    python3 \
    python3-pip \
    ripgrep \
  && rm -rf /var/lib/apt/lists/*

RUN useradd --create-home --shell /bin/bash sandbox
USER sandbox
WORKDIR /home/sandbox

CMD ["sleep", "infinity"]
```

Build:

```sh
docker build -t project-sandbox:bookworm-slim -f Dockerfile.sandbox .
```

## Config Toi Thieu

Tao config rieng cho sandbox. Nen dung default an toan.

```go
package sandbox

type Access string

const (
	AccessNone Access = "none"
	AccessRO   Access = "ro"
	AccessRW   Access = "rw"
)

type Scope string

const (
	ScopeSession Scope = "session"
	ScopeShared  Scope = "shared"
)

type Config struct {
	Image           string
	WorkspaceAccess Access
	Scope           Scope

	MemoryMB       int
	CPUs           float64
	TimeoutSec     int
	NetworkEnabled bool

	ReadOnlyRoot   bool
	CapDrop        []string
	Tmpfs          []string
	TmpfsSizeMB    int
	PidsLimit      int
	User           string
	MaxOutputBytes int

	ContainerPrefix string
	Workdir         string

	IdleHours        int
	MaxAgeDays       int
	PruneIntervalMin int
}

func DefaultConfig() Config {
	return Config{
		Image:           "project-sandbox:bookworm-slim",
		WorkspaceAccess: AccessRW,
		Scope:           ScopeSession,
		MemoryMB:        512,
		CPUs:            1.0,
		TimeoutSec:      300,
		NetworkEnabled:  false,
		ReadOnlyRoot:    true,
		CapDrop:         []string{"ALL"},
		Tmpfs:           []string{"/tmp", "/var/tmp", "/run"},
		PidsLimit:       256,
		MaxOutputBytes:  1 << 20,
		ContainerPrefix: "project-sbx-",
		Workdir:         "/workspace",
		IdleHours:        24,
		MaxAgeDays:       7,
		PruneIntervalMin: 5,
	}
}
```

Phase dau chi can `ScopeSession`. Co the de `ScopeShared` trong config nhung neu chua dung thi document ro.

## Public API Can Co

Module sandbox nen expose API toi thieu:

```go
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
```

Trong phase dau:

- `key` co the la session ID, vi du `"dev-session"`.
- `workspace` la absolute host path, vi du `/home/user/project/workspace`.
- Container duoc reuse theo `key`.

## Docker Availability Check

Truoc khi tao manager, verify Docker:

```go
func CheckDockerAvailable(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{.ServerVersion}}").CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker not available: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
```

Neu Docker khong san sang, fail closed. Khong fallback sang host exec trong sandbox path.

## Tao Container

Docker command nen co dang:

```sh
docker run -d \
  --name <container-name> \
  --label project.sandbox=true \
  --read-only \
  --tmpfs /tmp:noexec,nosuid,nodev \
  --tmpfs /var/tmp:noexec,nosuid,nodev \
  --tmpfs /run:noexec,nosuid,nodev \
  --cap-drop ALL \
  --security-opt no-new-privileges \
  --memory 512m \
  --cpus 1.0 \
  --pids-limit 256 \
  --network none \
  -v <host-workspace>:/workspace:rw \
  -w /workspace \
  project-sandbox:bookworm-slim \
  sleep infinity
```

Rules:

- Neu `ReadOnlyRoot=true`, them `--read-only`.
- Neu `NetworkEnabled=false`, them `--network none`.
- Neu `WorkspaceAccess=none`, khong mount workspace.
- Neu `WorkspaceAccess=ro`, mount `:ro`.
- Neu `WorkspaceAccess=rw`, mount `:rw`.
- Luon them `--security-opt no-new-privileges`.
- Mac dinh `--cap-drop ALL`.
- Luon dat label, vi du `project.sandbox=true`, de sau nay prune/debbuging.
- Ten container can sanitize tu key, tranh ky tu Docker khong chap nhan.

Sanitize key:

```go
func sanitizeKey(key string) string {
	safe := strings.NewReplacer(
		":", "-",
		"/", "-",
		" ", "-",
		".", "-",
	).Replace(key)
	if len(safe) > 50 {
		safe = safe[:50]
	}
	if safe == "" {
		return "default"
	}
	return safe
}
```

## Exec Command

Ham exec nen nhan command slice, khong nhan raw string trong core API.

Vi du:

```go
result, err := sb.Exec(ctx, []string{"python3", "-c", "print('hello')"}, "/workspace")
```

Neu can shell command cho demo:

```go
result, err := sb.Exec(ctx, []string{"sh", "-c", "python3 script.py"}, "/workspace")
```

Implementation:

- Dung `context.WithTimeout`.
- Goi `docker exec`.
- Them `-w <workDir>` neu co.
- Capture stdout/stderr bang limited buffer de tranh OOM.
- Non-zero exit code khong phai error cua Go; tra `ExecResult{ExitCode: n}`.
- Docker CLI failure moi tra Go error.

Pseudo:

```go
func (s *DockerSandbox) Exec(ctx context.Context, command []string, workDir string) (*ExecResult, error) {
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

	err := cmd.Run()
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			return nil, fmt.Errorf("docker exec: %w", err)
		}
	}

	return &ExecResult{
		ExitCode: exitCode,
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
	}, nil
}
```

`limitedBuffer`:

```go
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
```

## FsBridge Toi Thieu

Tao `FsBridge` de file operation di qua container, khong doc/ghi host truc tiep trong sandbox path.

API:

```go
type FsBridge struct {
	containerID string
	workdir     string
}

func NewFsBridge(containerID, workdir string) *FsBridge
func (b *FsBridge) ReadFile(ctx context.Context, path string) (string, error)
func (b *FsBridge) WriteFile(ctx context.Context, path, content string, appendMode bool) error
func (b *FsBridge) ListDir(ctx context.Context, path string) (string, error)
func (b *FsBridge) EditFile(ctx context.Context, path, oldString, newString string, replaceAll bool) error
```

Path rules:

- Empty path hoac `"."` -> `/workspace`.
- Relative path -> join vao `/workspace`.
- Absolute path chi chap nhan neu nam trong `/workspace`.
- Neu absolute path escape ra ngoai `/workspace`, fail error. Khong silently fallback.

Nen fail ro rang:

```go
func (b *FsBridge) resolvePath(path string) (string, error) {
	if path == "" || path == "." {
		return b.workdir, nil
	}
	if filepath.IsAbs(path) {
		cleaned := filepath.Clean(path)
		if cleaned == b.workdir || strings.HasPrefix(cleaned, b.workdir+"/") {
			return cleaned, nil
		}
		return "", fmt.Errorf("path escapes sandbox workdir: %s", path)
	}
	return filepath.Clean(filepath.Join(b.workdir, path)), nil
}
```

Read:

```go
docker exec <container> cat -- <resolved-path>
```

Write:

- Tao parent dir bang `mkdir -p`.
- Pipe content qua stdin:

```go
docker exec -i <container> sh -c 'cat > "$1"' sh <resolved-path>
```

Dung positional arg de tranh quote bug:

```go
_, stderr, code, err := b.dockerExec(ctx, []byte(content), "sh", "-c", "cat > \"$1\"", "sh", resolved)
```

Append:

```go
sh -c 'cat >> "$1"' sh <resolved-path>
```

List:

```go
docker exec <container> ls -la -- <resolved-path>
```

Edit:

- Read content qua `ReadFile`.
- Ap dung replace trong Go.
- Neu `replaceAll=false`, old string phai match dung 1 lan.
- Write lai content qua `WriteFile`.

```go
func applyEdit(content, oldStr, newStr string, replaceAll bool) (string, error) {
	if oldStr == "" {
		return "", fmt.Errorf("old_string is required")
	}
	count := strings.Count(content, oldStr)
	if count == 0 {
		return "", fmt.Errorf("old_string not found")
	}
	if !replaceAll && count > 1 {
		return "", fmt.Errorf("old_string found %d times; set replaceAll=true or use a more specific old_string", count)
	}
	if replaceAll {
		return strings.ReplaceAll(content, oldStr, newStr), nil
	}
	return strings.Replace(content, oldStr, newStr, 1), nil
}
```

## Path Mapping Cho Demo

Phase dau chua can multi-workspace phuc tap. Dung rule:

- Host workspace root mount vao `/workspace`.
- Moi command/file operation dung cwd `/workspace`.
- Neu sau nay co workspace con, them helper:

```go
func SandboxCwd(hostWorkspaceRoot, hostCwd, containerRoot string) (string, error) {
	rel, err := filepath.Rel(hostWorkspaceRoot, hostCwd)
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
```

## Manager Lifecycle

`DockerManager` nen:

- Giu map `key -> *DockerSandbox`.
- Neu key da co container, reuse.
- Neu chua co, tao container moi.
- Co `Release(key)` de `docker rm -f`.
- Co `ReleaseAll()`.
- Co background prune theo idle age / max age.
- Co `Stop()` de dung prune goroutine.

Skeleton:

```go
type DockerManager struct {
	config    Config
	sandboxes map[string]*DockerSandbox
	mu        sync.RWMutex
	stopCh    chan struct{}
}

func NewDockerManager(cfg Config) *DockerManager {
	m := &DockerManager{
		config: cfg,
		sandboxes: map[string]*DockerSandbox{},
		stopCh: make(chan struct{}),
	}
	m.startPruning()
	return m
}
```

Tranh silent fallback:

- Neu Docker fail, return error.
- Neu container tao fail, return error.
- Khong chay command tren host trong bat ky path nao cua sandbox.

## Error Hints

Tao helper de classification loi sandbox, phuc vu demo/log sau nay.

Patterns:

- Exit code 127 hoac `command not found` -> missing binary.
- `permission denied`, `EACCES` -> permission/workspace ro.
- `network is unreachable`, `name resolution` -> network disabled.
- `read-only file system`, `EROFS` -> write outside writable mount.
- `no space left`, `cannot allocate memory` -> resource limit.

API:

```go
func Hint(exitCode int, output string) string
func FsHint(err error) string
```

Khong can qua cau ky. Chi can message ro de nguoi debug biet loi do sandbox.

## Docker Compose Overlay Optional

Neu app Go chay trong Docker Compose, tao overlay nhu sau:

```yaml
services:
  app:
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock
    environment:
      - SANDBOX_IMAGE=project-sandbox:bookworm-slim
      - SANDBOX_WORKSPACE_ACCESS=rw
      - SANDBOX_MEMORY_MB=512
      - SANDBOX_CPUS=1.0
      - SANDBOX_TIMEOUT_SEC=300
      - SANDBOX_NETWORK=false
    group_add:
      - ${DOCKER_GID:-999}
```

Warning phai ghi ro:

- Mount Docker socket gan nhu trao quyen root tren host cho app container.
- Chi dung sau trusted network boundary.
- Phase sau co the chuyen rootless Docker, DinD, Sysbox, hoac VM isolation.

## Demo CLI Bat Buoc

Tao `cmd/sandbox-demo/main.go` de verify nhanh.

Yeu cau CLI:

```sh
go run ./cmd/sandbox-demo --workspace /tmp/sandbox-demo
```

CLI can lam:

1. Tao workspace neu chua co.
2. Check Docker available.
3. Tao manager voi default config.
4. Get sandbox voi key `"demo-session"`.
5. Ghi file `hello.py` trong sandbox:

```python
print("hello from sandbox")
```

6. Run:

```sh
python3 /workspace/hello.py
```

7. In stdout, phai co:

```text
hello from sandbox
```

8. Ghi file `data/input.txt` voi content `one`.
9. Edit `one` thanh `two`.
10. Read lai file, phai ra `two`.
11. List workspace.
12. Test network disabled bang command:

```sh
curl -I https://example.com
```

Lenh nay nen fail khi `NetworkEnabled=false`. Demo khong can assert qua chat che, chi can in exit code/output.
13. ReleaseAll va Stop manager.

Pseudo CLI flow:

```go
func main() {
	workspace := flag.String("workspace", "/tmp/sandbox-demo", "host workspace path")
	flag.Parse()

	ctx := context.Background()
	if err := os.MkdirAll(*workspace, 0755); err != nil {
		log.Fatal(err)
	}
	if err := sandbox.CheckDockerAvailable(ctx); err != nil {
		log.Fatal(err)
	}

	cfg := sandbox.DefaultConfig()
	mgr := sandbox.NewDockerManager(cfg)
	defer mgr.Stop()
	defer mgr.ReleaseAll(context.Background())

	sb, err := mgr.Get(ctx, "demo-session", *workspace)
	if err != nil {
		log.Fatal(err)
	}

	fs := sandbox.NewFsBridge(sb.ID(), cfg.Workdir)
	must(fs.WriteFile(ctx, "hello.py", `print("hello from sandbox")`+"\n", false))

	res, err := sb.Exec(ctx, []string{"python3", "/workspace/hello.py"}, cfg.Workdir)
	must(err)
	fmt.Printf("python exit=%d stdout=%s stderr=%s\n", res.ExitCode, res.Stdout, res.Stderr)

	must(fs.WriteFile(ctx, "data/input.txt", "one\n", false))
	must(fs.EditFile(ctx, "data/input.txt", "one", "two", false))
	content, err := fs.ReadFile(ctx, "data/input.txt")
	must(err)
	fmt.Printf("edited content=%q\n", content)

	listing, err := fs.ListDir(ctx, ".")
	must(err)
	fmt.Println(listing)

	netRes, err := sb.Exec(ctx, []string{"curl", "-I", "https://example.com"}, cfg.Workdir)
	must(err)
	fmt.Printf("network test exit=%d stdout=%s stderr=%s\n", netRes.ExitCode, netRes.Stdout, netRes.Stderr)
}
```

## Tests Bat Buoc

Viet unit tests cho:

- `sanitizeKey`.
- `limitedBuffer` under limit / over limit.
- `resolvePath` khong cho absolute path escape `/workspace`.
- `applyEdit`:
  - no match -> error
  - one match -> success
  - multiple match without replaceAll -> error
  - multiple match with replaceAll -> success
- `SandboxCwd`:
  - workspace root -> `/workspace`
  - workspace child -> `/workspace/child`
  - outside workspace -> error

Viet integration tests co build tag, vi can Docker:

```go
//go:build integration
```

Integration tests:

1. `TestSandboxExecPython`
   - tao temp workspace
   - tao sandbox
   - exec `python3 -c "print(40 + 2)"`
   - assert stdout co `42`

2. `TestSandboxFileWriteReadEdit`
   - write file qua FsBridge
   - read lai
   - edit
   - read lai
   - assert file tren host cung thay doi neu access `rw`

3. `TestSandboxWorkspaceReadOnly`
   - config `WorkspaceAccess=ro`
   - mount temp workspace
   - thu write file
   - assert fail permission/read-only

4. `TestSandboxNetworkDisabled`
   - config network false
   - exec curl example.com
   - assert exit non-zero hoac stderr co network/name resolution failure

5. `TestSandboxOutputLimit`
   - config max output nho, vi du 1024
   - command print output lon
   - assert output co truncated marker

Run:

```sh
go test ./internal/sandbox
go test -tags integration ./internal/sandbox
```

Neu Docker/image chua co, integration test nen skip voi message ro:

```go
if err := CheckDockerAvailable(ctx); err != nil {
	t.Skipf("docker unavailable: %v", err)
}
```

Va skip neu image khong ton tai hoac build image trong script rieng.

## Acceptance Criteria

Dung khi tat ca dieu kien sau pass:

- `docker build -t project-sandbox:bookworm-slim -f Dockerfile.sandbox .` thanh cong.
- `go test ./internal/sandbox` pass.
- `go run ./cmd/sandbox-demo --workspace /tmp/sandbox-demo` tao container, chay Python, ghi/read/edit/list file thanh cong.
- File duoc ghi trong container xuat hien tren host workspace khi `WorkspaceAccess=rw`.
- Sandbox mac dinh khong co network.
- Sandbox root filesystem read-only, chi workspace/tmpfs ghi duoc.
- Container bi xoa khi demo ket thuc.
- Code khong fallback sang host exec neu sandbox fail.

## Security Checklist

Can dam bao trong implementation:

- Khong bao gio chay command sandbox tren host khi Docker fail.
- Khong cho FsBridge doc/ghi absolute path ngoai `/workspace`.
- Khong mount workspace neu `WorkspaceAccess=none`.
- `WorkspaceAccess=ro` phai lam write fail.
- Mac dinh `NetworkEnabled=false`.
- Mac dinh `ReadOnlyRoot=true`.
- Mac dinh `CapDrop=["ALL"]`.
- Mac dinh `no-new-privileges`.
- Mac dinh tmpfs co `noexec,nosuid,nodev`.
- Output command bi gioi han.
- Command co timeout.
- Container co label de prune.
- Destroy container bang `docker rm -f`.

## Pitfalls Can Tranh

- Dung `os.ReadFile`/`os.WriteFile` truc tiep cho sandbox file operations. Trong sandbox path, file operation nen di qua `docker exec`.
- Silently fallback sang host exec khi Docker unavailable.
- Dung raw shell string trong core API. Core nen nhan `[]string`; wrapper demo co the dung `sh -c`.
- Cho absolute path escape `/workspace`.
- Quen `-i` khi write content qua stdin.
- Quote path bang string concat thieu an toan. Nen dung `sh -c 'cat > "$1"' sh <path>`.
- Khong cap stdout/stderr.
- Khong cleanup container sau demo/test.
- Chua build image ma test integration fail kho hieu. Hay skip/test message ro.

## Phase Sau

Sau khi sandbox chay duoc, cac phan co the lam tiep:

- Tool layer that wraps sandbox API: `exec`, `read_file`, `write_file`, `edit`, `list_files`.
- Policy layer truoc khi exec: deny dangerous commands, approval package install.
- Per-agent/per-session config.
- Scope key dung nghia: `session`, `agent`, `shared`.
- Map `working_dir` host -> container cwd day du.
- Docker socket alternative: rootless Docker, DinD, Sysbox, VM isolation.
- Audit logs.
- Metrics: container count, exec duration, exit code, prune count.
- UI cau hinh sandbox.

## Suggested Prompt Cho Coding Agent

Hay implement Docker sandbox module cho Go project theo file brief nay. Chi tap trung sandbox, khong xay agent loop hay UI.

Viec can lam:

1. Tao `Dockerfile.sandbox`.
2. Tao package `internal/sandbox` gom config, Docker manager, Docker sandbox exec, FsBridge, path helpers, error hints.
3. Tao demo CLI `cmd/sandbox-demo` de verify:
   - build/get sandbox
   - write Python file
   - run Python trong container
   - write/read/edit/list file
   - test network disabled
   - cleanup container
4. Tao unit tests cho path, edit, limited buffer, sanitize key.
5. Tao integration tests Docker voi build tag `integration`.

Rang buoc:

- Khong fallback sang host exec khi sandbox fail.
- File operations trong sandbox phai qua container.
- Mac dinh Docker hardening: read-only root, cap-drop ALL, no-new-privileges, network none, memory/cpu/pids limit, tmpfs security flags.
- Dung Docker CLI la du cho phase nay.
- Neu can gia dinh, uu tien default an toan va ghi ro trong comment.

Hoan thanh khi demo chay duoc Python va sua file trong workspace bind mount.
