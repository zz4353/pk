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

	// ReadOnlyRootSet allows callers to explicitly set ReadOnlyRoot to false
	// while still letting zero-value Config use the default.
	ReadOnlyRoot    bool
	ReadOnlyRootSet bool
	CapDrop         []string
	Tmpfs           []string
	TmpfsSizeMB     int
	PidsLimit       int
	User            string
	MaxOutputBytes  int

	ContainerPrefix string
	Workdir         string

	IdleHours        int
	MaxAgeDays       int
	PruneIntervalMin int
}

func DefaultConfig() Config {
	return Config{
		Image:             "project-sandbox:bookworm-slim",
		WorkspaceAccess:   AccessRW,
		Scope:             ScopeSession,
		MemoryMB:          512,
		CPUs:              1.0,
		TimeoutSec:        300,
		NetworkEnabled:    false,
		ReadOnlyRoot:      true,
		ReadOnlyRootSet:   true,
		CapDrop:           []string{"ALL"},
		Tmpfs:             []string{"/tmp", "/var/tmp", "/run"},
		PidsLimit:         256,
		MaxOutputBytes:    1 << 20,
		ContainerPrefix:   "project-sbx-",
		Workdir:           "/workspace",
		IdleHours:         24,
		MaxAgeDays:        7,
		PruneIntervalMin:  5,
	}
}

func normalizeConfig(cfg Config) Config {
	def := DefaultConfig()

	normalized := def
	if cfg.Image != "" {
		normalized.Image = cfg.Image
	}
	if cfg.WorkspaceAccess != "" {
		normalized.WorkspaceAccess = cfg.WorkspaceAccess
	}
	if cfg.Scope != "" {
		normalized.Scope = cfg.Scope
	}
	if cfg.MemoryMB != 0 {
		normalized.MemoryMB = cfg.MemoryMB
	}
	if cfg.CPUs != 0 {
		normalized.CPUs = cfg.CPUs
	}
	if cfg.TimeoutSec != 0 {
		normalized.TimeoutSec = cfg.TimeoutSec
	}
	if cfg.NetworkEnabled {
		normalized.NetworkEnabled = true
	}
	if cfg.ReadOnlyRootSet {
		normalized.ReadOnlyRoot = cfg.ReadOnlyRoot
		normalized.ReadOnlyRootSet = true
	}
	if cfg.CapDrop != nil {
		normalized.CapDrop = cfg.CapDrop
	}
	if cfg.Tmpfs != nil {
		normalized.Tmpfs = cfg.Tmpfs
	}
	if cfg.TmpfsSizeMB != 0 {
		normalized.TmpfsSizeMB = cfg.TmpfsSizeMB
	}
	if cfg.PidsLimit != 0 {
		normalized.PidsLimit = cfg.PidsLimit
	}
	if cfg.User != "" {
		normalized.User = cfg.User
	}
	if cfg.MaxOutputBytes != 0 {
		normalized.MaxOutputBytes = cfg.MaxOutputBytes
	}
	if cfg.ContainerPrefix != "" {
		normalized.ContainerPrefix = cfg.ContainerPrefix
	}
	if cfg.Workdir != "" {
		normalized.Workdir = cfg.Workdir
	}
	if cfg.IdleHours != 0 {
		normalized.IdleHours = cfg.IdleHours
	}
	if cfg.MaxAgeDays != 0 {
		normalized.MaxAgeDays = cfg.MaxAgeDays
	}
	if cfg.PruneIntervalMin < 0 {
		normalized.PruneIntervalMin = 0
	} else if cfg.PruneIntervalMin > 0 {
		normalized.PruneIntervalMin = cfg.PruneIntervalMin
	}
	return normalized
}

func validateConfig(cfg Config) error {
	if cfg.Image == "" {
		return configError("image is required")
	}
	if cfg.Workdir == "" {
		return configError("workdir is required")
	}
	switch cfg.WorkspaceAccess {
	case AccessNone, AccessRO, AccessRW:
	default:
		return configError("workspace access must be none, ro, or rw")
	}
	switch cfg.Scope {
	case ScopeSession, ScopeShared:
	default:
		return configError("scope must be session or shared")
	}
	if cfg.MemoryMB < 0 {
		return configError("memory_mb cannot be negative")
	}
	if cfg.CPUs < 0 {
		return configError("cpus cannot be negative")
	}
	if cfg.TimeoutSec < 0 {
		return configError("timeout_sec cannot be negative")
	}
	if cfg.TmpfsSizeMB < 0 {
		return configError("tmpfs_size_mb cannot be negative")
	}
	if cfg.PidsLimit < 0 {
		return configError("pids_limit cannot be negative")
	}
	if cfg.MaxOutputBytes < 0 {
		return configError("max_output_bytes cannot be negative")
	}
	if cfg.IdleHours < 0 {
		return configError("idle_hours cannot be negative")
	}
	if cfg.MaxAgeDays < 0 {
		return configError("max_age_days cannot be negative")
	}
	return nil
}

type configError string

func (e configError) Error() string {
	return "invalid sandbox config: " + string(e)
}
