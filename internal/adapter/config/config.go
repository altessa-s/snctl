// Copyright 2026 ALTESSA SOLUTIONS INC.
// Use of this source code is governed by the MIT license that can be found in
// the LICENSE file.

package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/altessa-s/snctl/internal/domain"
)

// The environment variables that select profiles and local paths.
const (
	EnvProfile   = "SNCTL_PROFILE"
	EnvConfigDir = "SNCTL_CONFIG_DIR"
	EnvCacheDir  = "SNCTL_CACHE_DIR"
)

// DefaultProfile is the profile used when none is named.
const DefaultProfile = "default"

// appDir is the directory snctl keeps under the system's base directories.
const appDir = "snctl"

// tokenFile is the name of the token file inside a profile's directory.
const tokenFile = "token.json"

// profileName matches 1 to 64 characters of a-z, 0-9, _ and -, starting with a letter or digit.
var profileName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// ErrProfile means a profile name is not a safe directory name.
var ErrProfile = errors.New("a profile name is 1-64 characters of a-z, 0-9, _ and -, starting with a letter or digit")

// Config is where a profile keeps its token and the cache, and which hosts
// it talks to.
type Config struct {
	Budget  Budget
	Budgets Budgets
	TTL     time.Duration
	Offline bool
	Profile string
	// ConfigRoot is the directory of every profile's directory, and
	// ConfigDir the profile's own, which holds its token file.
	ConfigRoot string
	ConfigDir  string
	// CacheDir is the cache directory of every profile; each profile's
	// cache is the subdirectory named after it, and shares nothing.
	CacheDir  string
	TokenPath string
	Endpoint  string
	// ConfigFile is the configuration file read, present or not, and
	// ProfileTable whether it holds a table of the profile's own.
	ConfigFile   string
	ProfileTable bool
	// Secrets is the token backend, BackendFile or BackendKeychain, and
	// SecretsSource what chose it.
	Secrets       string
	SecretsSource string
	// KeychainService is SNCTL_KEYCHAIN_SERVICE, or empty for the default.
	KeychainService string
}

// BaseDirs are the system's per-user configuration and cache directories.
type BaseDirs struct {
	Config string
	Cache  string
}

// SystemDirs are the base directories of this machine and user.
func SystemDirs() (BaseDirs, error) {
	cfg, err := os.UserConfigDir()
	if err != nil {
		return BaseDirs{}, fmt.Errorf("find the configuration directory: %w", err)
	}

	cache, err := os.UserCacheDir()
	if err != nil {
		return BaseDirs{}, fmt.Errorf("find the cache directory: %w", err)
	}

	return BaseDirs{Config: cfg, Cache: cache}, nil
}

// Load resolves the configuration from env (not the process environment),
// the --profile flag and the base directories, without a configuration
// file. The flag wins over SNCTL_PROFILE; SNCTL_CONFIG_DIR and
// SNCTL_CACHE_DIR replace the snctl directories under dirs.
func Load(env map[string]string, profileFlag string, dirs BaseDirs) (Config, error) {
	return LoadFrom(env, profileFlag, dirs, nil)
}

// chooseProfile is the profile --profile names, else SNCTL_PROFILE, else the default, or ErrProfile when the name is
// not a valid profile name.
func chooseProfile(env map[string]string, profileFlag string) (string, error) {
	profile := profileFlag
	if profile == "" {
		profile = env[EnvProfile]
	}

	if profile == "" {
		profile = DefaultProfile
	}

	if !profileName.MatchString(profile) {
		return "", fmt.Errorf("profile %q: %w", profile, ErrProfile)
	}

	return profile, nil
}

// baseDirs is snctl's configuration and cache roots: the SNCTL_CONFIG_DIR and SNCTL_CACHE_DIR overrides, else snctl's
// directory under the platform's. It fails when neither names a directory.
func baseDirs(env map[string]string, dirs BaseDirs) (configRoot, cacheDir string, err error) {
	configRoot = env[EnvConfigDir]
	if configRoot == "" {
		if dirs.Config == "" {
			return "", "", errors.New("no configuration directory: set " + EnvConfigDir)
		}

		configRoot = filepath.Join(dirs.Config, appDir)
	}

	cacheDir = env[EnvCacheDir]
	if cacheDir == "" {
		if dirs.Cache == "" {
			return "", "", errors.New("no cache directory: set " + EnvCacheDir)
		}

		cacheDir = filepath.Join(dirs.Cache, appDir)
	}

	return configRoot, cacheDir, nil
}

// readFile reads and parses the configuration file at path through read. A missing file, or a nil read, is an empty
// configuration; a parse error names the path.
func readFile(path string, read ReadFunc) (File, error) {
	if read == nil {
		return File{}, nil
	}

	data, exists, err := read(path)
	if err != nil || !exists {
		return File{}, err
	}

	file, err := ParseFile(data)
	if err != nil {
		return File{}, fmt.Errorf("%s: %w", path, err)
	}

	return file, nil
}

// LoadFrom is Load with the configuration file read through read: the file
// is SNCTL_CONFIG_FILE, or config.toml in the snctl configuration directory.
// A nil read reads no file. The token backend is SNCTL_SECRETS, then the
// profile's table, then the file's [secrets], then the file backend.
func LoadFrom(env map[string]string, profileFlag string, dirs BaseDirs, read ReadFunc) (Config, error) {
	profile, err := chooseProfile(env, profileFlag)
	if err != nil {
		return Config{}, err
	}

	configRoot, cacheDir, err := baseDirs(env, dirs)
	if err != nil {
		return Config{}, err
	}

	configPath := env[EnvConfigFile]
	if configPath == "" {
		configPath = filepath.Join(configRoot, configFile)
	}

	file, err := readFile(configPath, read)
	if err != nil {
		return Config{}, err
	}

	backend, source, err := backendOf(env, file, profile)
	if err != nil {
		return Config{}, err
	}

	endpoint, err := domain.Endpoint(file.Profiles[profile].Endpoint)
	if err != nil {
		return Config{}, err
	}

	budgets, err := budgetsOf(env, file)
	if err != nil {
		return Config{}, err
	}

	ttl, offline, err := cacheSettings(env, file, profile)
	if err != nil {
		return Config{}, err
	}

	configDir := filepath.Join(configRoot, profile)
	_, table := file.Profiles[profile]

	return Config{
		Budget: budgets.Of(profile), Budgets: budgets, TTL: ttl, Offline: offline,
		ConfigRoot:      configRoot,
		ProfileTable:    table,
		Profile:         profile,
		ConfigDir:       configDir,
		CacheDir:        cacheDir,
		TokenPath:       filepath.Join(configDir, tokenFile),
		Endpoint:        endpoint,
		ConfigFile:      configPath,
		Secrets:         backend,
		SecretsSource:   source,
		KeychainService: env[EnvKeychainService],
	}, nil
}

// Environ is the process environment as a map, for Load.
func Environ() map[string]string {
	env := map[string]string{}

	for _, kv := range os.Environ() {
		if key, value, ok := strings.Cut(kv, "="); ok {
			env[key] = value
		}
	}

	return env
}
