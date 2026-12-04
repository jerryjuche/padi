package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the M1 subset of config/gateway.yaml. Secrets are never read from
// this file; their environment variable names are configurable instead.
type Config struct {
	PoliciesFile string `yaml:"policies_file"`
	HTTP         struct {
		Listen       string `yaml:"listen"`
		UIOrigin     string `yaml:"ui_origin"`
		CookieDomain string `yaml:"cookie_domain"`
	} `yaml:"http"`
	Telegram struct {
		PollTimeoutS    int `yaml:"poll_timeout_s"`
		EditIntervalMS  int `yaml:"edit_interval_ms"`
		MaxMessageChars int `yaml:"max_message_chars"`
		PhotoMaxMB      int `yaml:"photo_max_mb"`
	} `yaml:"telegram"`
	Sessions struct {
		MaxSessions            int `yaml:"max_sessions"`
		MinFreeMemMB           int `yaml:"min_free_mem_mb"`
		WorkspaceRetentionDays int `yaml:"workspace_retention_days"`
		WorkspaceMaxMB         int `yaml:"workspace_max_mb"`
	} `yaml:"sessions"`
	Container struct {
		Image           string  `yaml:"image"`
		Runtime         string  `yaml:"runtime"`
		InternalNetwork bool    `yaml:"internal_network"`
		MemoryMB        int     `yaml:"memory_mb"`
		CPUs            float64 `yaml:"cpus"`
		Pids            int     `yaml:"pids"`
		Network         string  `yaml:"network"`
		RouterHostIP    string  `yaml:"router_host_ip"`
		Proxy           string  `yaml:"proxy"`
		BundleMaxMB     int     `yaml:"bundle_max_mb"`
	} `yaml:"container"`
	OpenCode struct {
		Model          string `yaml:"model"`
		RouterBaseURL  string `yaml:"router_base_url"`
		RouterTokenEnv string `yaml:"router_token_env"`
		Aliases        struct {
			Build    string `yaml:"build"`
			Plan     string `yaml:"plan"`
			Research string `yaml:"research"`
			Chat     string `yaml:"chat"`
			Small    string `yaml:"small"`
			Think    string `yaml:"think"`
			Vision   string `yaml:"vision"`
			Eval     string `yaml:"eval"`
		} `yaml:"aliases"`
		LSP       bool `yaml:"lsp"`
		Snapshots bool `yaml:"snapshots"`
	} `yaml:"opencode"`
	Git struct {
		CacheDir      string `yaml:"cache_dir"`
		WorkspacesDir string `yaml:"workspaces_dir"`
		QuarantineDir string `yaml:"quarantine_dir"`
		VerifyDir     string `yaml:"verify_dir"`
		DefaultRepo   string `yaml:"default_repo"`
	} `yaml:"git"`
	Store struct {
		DSNEnv string `yaml:"dsn_env"`
	} `yaml:"store"`
	Approvals struct {
		TTL string `yaml:"ttl"`
	} `yaml:"approvals"`
	ContractDefaults struct {
		WallMinutes        int `yaml:"wall_minutes"`
		MaxTokens          int `yaml:"max_tokens"`
		MaxToolCalls       int `yaml:"max_tool_calls"`
		MaxFilesChanged    int `yaml:"max_files_changed"`
		MaxFixLoops        int `yaml:"max_fix_loops"`
		CheckpointEveryMin int `yaml:"checkpoint_every_min"`
	} `yaml:"contract_defaults"`
	Risk struct {
		StaleDays        int     `yaml:"stale_days"`
		HighFixDensity   float64 `yaml:"high_fix_density"`
		HighCommits90d   int     `yaml:"high_commits_90d"`
		HighChangeSize   float64 `yaml:"high_change_size"`
		MediumChangeSize float64 `yaml:"medium_change_size"`
		IncidentMedium   int     `yaml:"incident_medium"`
		IncidentHigh     int     `yaml:"incident_high"`
	} `yaml:"risk"`
	GitHub struct {
		APIURL       string `yaml:"api_url"`
		DefaultDraft bool   `yaml:"default_draft"`
	} `yaml:"github"`
	// Research points at egress-proxy's hardened /v1/research API. The gateway
	// never dials the public internet directly.
	Research struct {
		EgressURL  string `yaml:"egress_url"`
		TokenEnv   string `yaml:"token_env"`
		MaxResults int    `yaml:"max_results"`
	} `yaml:"research"`
	// MCP is the internal Streamable HTTP hub containers can reach.
	MCP struct {
		Listen  string   `yaml:"listen"`
		Origins []string `yaml:"origins"`
	} `yaml:"mcp"`
	Connectors struct {
		RegistryFile      string `yaml:"registry_file"`
		MasterKeyEnv      string `yaml:"master_key_env"`
		GitHubClientIDEnv string `yaml:"github_client_id_env"`
		// GitHubTokenEnv names the environment variable holding a PAT for the
		// GitHub MCP server, which rejects device-flow user tokens.
		GitHubTokenEnv string `yaml:"github_token_env"`
		PublicBaseURL  string `yaml:"public_base_url"`
	} `yaml:"connectors"`
}

func (c Config) ApprovalTTL() (time.Duration, error) {
	if c.Approvals.TTL == "" {
		return 30 * time.Minute, nil
	}
	d, err := time.ParseDuration(c.Approvals.TTL)
	if err != nil {
		return 0, fmt.Errorf("gateway: invalid approvals.ttl %q: %w", c.Approvals.TTL, err)
	}
	return d, nil
}

func (c Config) OpenCodeAlias(purpose string) string {
	alias := c.openCodeAliasMap()[purpose]
	if alias == "" {
		return c.OpenCode.Model
	}
	return alias
}

// TaskModel maps a workspace agent to its router alias. Research shares the
// read-only plan alias; build and plan stay independent in router.yaml.
func (c Config) TaskModel(agent string) string {
	switch agent {
	case "build":
		return c.OpenCodeAlias("build")
	case "plan", "research":
		return c.OpenCodeAlias("plan")
	case "think":
		return c.OpenCodeAlias("think")
	default:
		return c.OpenCodeAlias("plan")
	}
}

// DirectModel is the alias for gateway-only conversation turns. It never
// becomes a workspace model and keeps working when task aliases are disabled.
func (c Config) DirectModel() string { return c.OpenCodeAlias("chat") }

// LightModel is reserved for summaries and routing classification.
func (c Config) LightModel() string { return c.OpenCodeAlias("small") }

func (c Config) openCodeAliasMap() map[string]string {
	o := c.OpenCode
	return map[string]string{
		"build": o.Aliases.Build, "plan": o.Aliases.Plan,
		"research": o.Aliases.Research, "chat": o.Aliases.Chat,
		"small": o.Aliases.Small, "think": o.Aliases.Think, "eval": o.Aliases.Eval,
		"vision": o.Aliases.Vision,
	}
}

func defaults() Config {
	var c Config
	c.PoliciesFile = "config/policies.yaml"
	c.HTTP.Listen = ":8080"
	c.Telegram.PollTimeoutS = 30
	c.Telegram.EditIntervalMS = 1200
	c.Telegram.MaxMessageChars = 3800
	c.Telegram.PhotoMaxMB = 10
	c.Sessions.MaxSessions = 1
	c.Sessions.MinFreeMemMB = 3000
	c.Sessions.WorkspaceRetentionDays = 7
	c.Sessions.WorkspaceMaxMB = 2048
	c.Container.Image = "sandbox-agent-session:latest"
	c.Container.Runtime = "runc"
	c.Container.MemoryMB = 2560
	c.Container.CPUs = 1
	c.Container.Pids = 512
	c.Container.Network = "agent-session-net"
	c.Container.BundleMaxMB = 200
	c.OpenCode.Model = "padi/agent-build"
	c.OpenCode.RouterBaseURL = "http://router:8090/v1"
	c.OpenCode.RouterTokenEnv = "ROUTER_TOKEN"
	c.OpenCode.Aliases.Build = "padi/agent-build"
	c.OpenCode.Aliases.Plan = "padi/agent-plan"
	c.OpenCode.Aliases.Research = "padi/agent-plan"
	c.OpenCode.Aliases.Chat = "padi/agent-chat"
	c.OpenCode.Aliases.Small = "padi/agent-small"
	c.OpenCode.Aliases.Think = "padi/agent-think"
	c.OpenCode.Aliases.Vision = "padi/agent-vision"
	c.OpenCode.Aliases.Eval = "padi/agent-eval"
	c.OpenCode.LSP = false
	c.OpenCode.Snapshots = false
	c.Git.CacheDir = "/srv/agent/cache/repos"
	c.Git.WorkspacesDir = "/srv/agent/workspaces"
	c.Git.QuarantineDir = "/srv/agent/quarantine"
	c.Git.VerifyDir = "/srv/agent/verify"
	c.Store.DSNEnv = "DATABASE_URL"
	c.Approvals.TTL = "30m"
	c.ContractDefaults.WallMinutes = 45
	c.ContractDefaults.MaxTokens = 400000
	c.ContractDefaults.MaxToolCalls = 200
	c.ContractDefaults.MaxFilesChanged = 40
	c.ContractDefaults.MaxFixLoops = 3
	c.ContractDefaults.CheckpointEveryMin = 10
	c.Risk.StaleDays = 180
	c.Risk.HighFixDensity = 0.4
	c.Risk.HighCommits90d = 3
	c.Risk.HighChangeSize = 0.5
	c.Risk.MediumChangeSize = 0.2
	c.Risk.IncidentMedium = 1
	c.Risk.IncidentHigh = 2
	c.GitHub.APIURL = "https://api.github.com"
	c.GitHub.DefaultDraft = true
	c.Research.EgressURL = "http://egress-proxy:3129"
	c.Research.TokenEnv = "ROUTER_TOKEN"
	c.Research.MaxResults = 6
	c.MCP.Listen = ":8081"
	c.MCP.Origins = []string{"http://gateway:8081", "http://localhost:8081", "http://127.0.0.1:8081"}
	c.Connectors.RegistryFile = "config/connectors.yaml"
	c.Connectors.MasterKeyEnv = "PADI_CONNECTOR_MASTER_KEY"
	c.Connectors.GitHubTokenEnv = "GITHUB_MCP_TOKEN"
	c.Connectors.GitHubClientIDEnv = "GITHUB_OAUTH_CLIENT_ID"
	return c
}

func loadConfig(path string) (Config, error) {
	c := defaults()
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("gateway: read config %s: %w", path, err)
	}
	if err := yaml.Unmarshal(raw, &c); err != nil {
		return Config{}, fmt.Errorf("gateway: parse config %s: %w", path, err)
	}
	if err := c.validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

func (c Config) validate() error {
	if c.Sessions.MaxSessions != 1 {
		return fmt.Errorf("gateway: M1 supports max_sessions=1 only, got %d", c.Sessions.MaxSessions)
	}
	if c.Container.MemoryMB <= 0 || c.Container.CPUs <= 0 || c.Container.Pids <= 0 {
		return fmt.Errorf("gateway: container limits must be positive")
	}
	if c.Container.Network == "" {
		return fmt.Errorf("gateway: container.network is required")
	}
	if c.OpenCode.Model == "" || !strings.Contains(c.OpenCode.Model, "/") {
		return fmt.Errorf("gateway: opencode.model must be provider/id")
	}
	if c.OpenCode.RouterBaseURL == "" || !strings.Contains(c.OpenCode.RouterBaseURL, "://") {
		return fmt.Errorf("gateway: opencode.router_base_url must be an http(s) URL")
	}
	if c.OpenCode.RouterTokenEnv == "" {
		return fmt.Errorf("gateway: opencode.router_token_env is required")
	}
	for name, alias := range c.openCodeAliasMap() {
		if alias == "" || !strings.Contains(alias, "/") {
			return fmt.Errorf("gateway: opencode.aliases.%s must be provider/alias", name)
		}
	}
	if c.Git.CacheDir == "" || c.Git.WorkspacesDir == "" {
		return fmt.Errorf("gateway: git cache/workspace dirs are required")
	}
	if c.Store.DSNEnv == "" {
		return fmt.Errorf("gateway: store.dsn_env is required")
	}
	if c.PoliciesFile == "" {
		return fmt.Errorf("gateway: policies_file is required")
	}
	if _, err := c.ApprovalTTL(); err != nil {
		return err
	}
	if c.ContractDefaults.WallMinutes <= 0 || c.ContractDefaults.MaxTokens <= 0 ||
		c.ContractDefaults.MaxToolCalls <= 0 || c.ContractDefaults.MaxFilesChanged <= 0 ||
		c.ContractDefaults.MaxFixLoops <= 0 || c.ContractDefaults.CheckpointEveryMin <= 0 {
		return fmt.Errorf("gateway: contract defaults must be positive")
	}
	if c.Risk.StaleDays <= 0 || c.Risk.HighCommits90d <= 0 || c.Risk.IncidentMedium <= 0 || c.Risk.IncidentHigh <= 0 {
		return fmt.Errorf("gateway: risk thresholds must be positive")
	}
	if c.GitHub.APIURL == "" || !strings.Contains(c.GitHub.APIURL, "://") {
		return fmt.Errorf("gateway: github.api_url must be an http(s) URL")
	}
	if c.Research.EgressURL != "" && !strings.Contains(c.Research.EgressURL, "://") {
		return fmt.Errorf("gateway: research.egress_url must be an http(s) URL or empty")
	}
	if c.Research.MaxResults < 1 || c.Research.MaxResults > 10 {
		return fmt.Errorf("gateway: research.max_results must be 1-10")
	}
	if c.MCP.Listen != "" && !strings.Contains(c.MCP.Listen, ":") {
		return fmt.Errorf("gateway: mcp.listen must be host:port")
	}
	if c.Connectors.MasterKeyEnv == "" {
		return fmt.Errorf("gateway: connectors.master_key_env is required")
	}
	return nil
}

// secretFromEnv returns a required environment value without ever logging it.
func secretFromEnv(name, label string) (string, error) {
	return secretFromEnvAny(label, name)
}

// secretFromEnvAny accepts the first non-empty name, so a documented env var
// and its earlier alias can both be used without duplicating configuration.
func secretFromEnvAny(label string, names ...string) (string, error) {
	for _, name := range names {
		if v := os.Getenv(name); v != "" {
			return v, nil
		}
	}
	return "", fmt.Errorf("gateway: %s missing (set %s)", label, strings.Join(names, " or "))
}
