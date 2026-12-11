// Package docker inspects the engine behind the active Docker context,
// read-only, through the Engine API.
package docker

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/mranandkumarsharma/forge/internal/domain"
)

// Endpoint is where the active context points.
type Endpoint struct {
	Context string // context name, or "DOCKER_HOST"
	Host    string // e.g. unix:///Users/me/.colima/default/docker.sock
}

const defaultHost = "unix:///var/run/docker.sock"

// env abstracts the process environment for tests.
type env struct {
	getenv func(string) string
	home   string
}

// ResolveEndpoint finds the active Docker endpoint the way the docker CLI
// does: DOCKER_HOST, then DOCKER_CONTEXT, then currentContext in
// config.json, then the default socket. It reads files only; it never
// changes the active context.
func ResolveEndpoint() (Endpoint, error) {
	home, _ := os.UserHomeDir()
	return resolve(env{getenv: os.Getenv, home: home})
}

func resolve(e env) (Endpoint, error) {
	if h := e.getenv("DOCKER_HOST"); h != "" {
		return Endpoint{Context: "DOCKER_HOST", Host: h}, nil
	}
	cfgDir := e.getenv("DOCKER_CONFIG")
	if cfgDir == "" {
		cfgDir = filepath.Join(e.home, ".docker")
	}
	name := e.getenv("DOCKER_CONTEXT")
	if name == "" {
		var cfg struct {
			CurrentContext string `json:"currentContext"`
		}
		b, err := os.ReadFile(filepath.Join(cfgDir, "config.json"))
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return Endpoint{}, fmt.Errorf("reading docker config: %w", err)
		default:
			if err := json.Unmarshal(b, &cfg); err != nil {
				return Endpoint{}, fmt.Errorf("parsing docker config.json: %w", err)
			}
		}
		name = cfg.CurrentContext
	}
	if name == "" || name == "default" {
		return Endpoint{Context: "default", Host: defaultHost}, nil
	}

	// Context metadata lives in contexts/meta/<sha256(name)>/meta.json.
	sum := sha256.Sum256([]byte(name))
	metaPath := filepath.Join(cfgDir, "contexts", "meta", hex.EncodeToString(sum[:]), "meta.json")
	b, err := os.ReadFile(metaPath)
	if err != nil {
		return Endpoint{}, fmt.Errorf("docker context %q: %w: %w", name, err, domain.ErrUnavailable)
	}
	var meta struct {
		Endpoints map[string]struct {
			Host string `json:"Host"`
		} `json:"Endpoints"`
	}
	if err := json.Unmarshal(b, &meta); err != nil {
		return Endpoint{}, fmt.Errorf("parsing docker context %q: %w", name, err)
	}
	host := meta.Endpoints["docker"].Host
	if host == "" {
		return Endpoint{}, fmt.Errorf("docker context %q has no docker endpoint", name)
	}
	return Endpoint{Context: name, Host: host}, nil
}

// knownSockets are where common engines put their sockets, relative to home.
var knownSockets = []string{
	".colima/*/docker.sock",     // Colima (one per profile)
	".docker/run/docker.sock",   // Docker Desktop
	".orbstack/run/docker.sock", // OrbStack
	".rd/docker.sock",           // Rancher Desktop
}

// otherEngineSockets lists existing engine sockets other than the active
// endpoint. It only checks that the files exist; it connects to nothing.
func otherEngineSockets(home, active string) []string {
	var out []string
	for _, pat := range knownSockets {
		matches, _ := filepath.Glob(filepath.Join(home, pat))
		for _, m := range matches {
			if info, err := os.Stat(m); err == nil && info.Mode()&os.ModeSocket != 0 && m != active {
				out = append(out, m)
			}
		}
	}
	return out
}

// socketPath returns the filesystem path of a unix:// endpoint.
func (e Endpoint) socketPath() (string, error) {
	p, ok := strings.CutPrefix(e.Host, "unix://")
	if !ok {
		return "", fmt.Errorf("docker endpoint %q: only unix sockets are supported: %w", e.Host, domain.ErrUnsupported)
	}
	return p, nil
}
