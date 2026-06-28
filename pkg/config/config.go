package config

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// SyncPair defines the configuration for a single synchronization job.
type SyncPair struct {
	Name           string   `yaml:"name"`
	Src            string   `yaml:"src"`
	Dst            string   `yaml:"dst"`
	Mode           string   `yaml:"mode"`            // twoway, oneway-incremental, oneway-mirror
	ConflictPolicy string   `yaml:"conflict_policy"` // interactive, newest-wins, backup, src-wins, dst-wins
	Exclude        []string `yaml:"exclude"`
}

// Config is the root configuration structure containing multiple sync pairs.
type Config struct {
	SyncPairs []SyncPair `yaml:"sync_pairs"`
}

// LoadConfig reads and parses the YAML configuration file.
// If the file does not exist, it automatically creates a default template.
func LoadConfig(path string) (*Config, error) {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		fmt.Printf("Configuration file '%s' not found. Generating a default template...\n", path)
		// Pre-create sample folders to prevent path validation failure on startup
		_ = os.MkdirAll("./folder_a", 0755)
		_ = os.MkdirAll("./folder_b", 0755)

		defaultCfg := &Config{
			SyncPairs: []SyncPair{
				{
					Name:           "default-sync-pair",
					Src:            "./folder_a",
					Dst:            "./folder_b",
					Mode:           "twoway",
					ConflictPolicy: "interactive",
					Exclude:        []string{".git", "*.tmp", ".DS_Store"},
				},
			},
		}
		if err := SaveConfig(path, defaultCfg); err != nil {
			return nil, fmt.Errorf("failed to generate default config template: %w", err)
		}
	}

	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("failed to open config file: %w", err)
	}
	defer file.Close()

	var cfg Config
	decoder := yaml.NewDecoder(file)
	if err := decoder.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("failed to decode config file: %w", err)
	}

	// Validate configuration
	for i, pair := range cfg.SyncPairs {
		if pair.Name == "" {
			return nil, fmt.Errorf("sync_pair[%d] has no name", i)
		}
		if pair.Src == "" || pair.Dst == "" {
			return nil, fmt.Errorf("sync_pair '%s' must specify both src and dst", pair.Name)
		}
		// Convert to absolute paths to make operations robust
		srcAbs, err := filepath.Abs(pair.Src)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve absolute path for src '%s': %w", pair.Src, err)
		}
		dstAbs, err := filepath.Abs(pair.Dst)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve absolute path for dst '%s': %w", pair.Dst, err)
		}
		cfg.SyncPairs[i].Src = srcAbs
		cfg.SyncPairs[i].Dst = dstAbs

		// Validate mode
		switch pair.Mode {
		case "twoway", "oneway-incremental", "oneway-mirror":
			// valid
		case "":
			cfg.SyncPairs[i].Mode = "twoway" // default
		default:
			return nil, fmt.Errorf("invalid mode '%s' for sync_pair '%s'", pair.Mode, pair.Name)
		}

		// Validate conflict policy
		switch pair.ConflictPolicy {
		case "interactive", "newest-wins", "backup", "src-wins", "dst-wins":
			// valid
		case "":
			cfg.SyncPairs[i].ConflictPolicy = "interactive" // default
		default:
			return nil, fmt.Errorf("invalid conflict_policy '%s' for sync_pair '%s'", pair.ConflictPolicy, pair.Name)
		}
	}

	return &cfg, nil
}

// SaveConfig writes the Config structure back to a YAML file.
func SaveConfig(path string, cfg *Config) error {
	file, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("failed to create config file: %w", err)
	}
	defer file.Close()

	encoder := yaml.NewEncoder(file)
	encoder.SetIndent(2)
	if err := encoder.Encode(cfg); err != nil {
		return fmt.Errorf("failed to encode config to yaml: %w", err)
	}
	return nil
}

