// Profile and bundle support, mirroring DeepSeek Harness's dsh concepts:
// a profile is a named composition of plugins plus config, and a bundle is a
// manifest that names the plugins it stacks.
package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/HongSon04/HarnessGo/v2/internal/config"
)

// Profile is a named, self-contained composition of plugins and config.
type Profile struct {
	Name    string            `json:"name"`
	Plugins []string          `json:"plugins"`
	Config  map[string]any    `json:"config,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// Bundle is a distribution manifest that stacks plugins.
type Bundle struct {
	Name        string   `json:"name"`
	Version     string   `json:"version,omitempty"`
	Description string   `json:"description,omitempty"`
	Plugins     []string `json:"plugins"`
}

func validateName(kind, name string) error {
	if name == "" {
		return fmt.Errorf("%s needs a name", kind)
	}
	if name == "." || name == ".." || strings.Contains(name, "..") ||
		strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, 0) ||
		filepath.IsAbs(name) || filepath.VolumeName(name) != "" {
		return fmt.Errorf("invalid %s name %q", kind, name)
	}
	return nil
}

func evalExistingSymlinks(path string) (string, error) {
	cleaned := filepath.Clean(path)
	var missing []string
	cur := cleaned
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return resolved, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		missing = append(missing, filepath.Base(cur))
		cur = parent
	}
}

func resolveContainedPath(base, rel string) (string, error) {
	if rel == "" {
		return "", errors.New("relative path is empty")
	}
	if strings.ContainsRune(rel, 0) || filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" {
		return "", fmt.Errorf("path %q escapes base directory", rel)
	}
	for _, seg := range strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return "", fmt.Errorf("path %q escapes base directory", rel)
		}
	}
	absBase, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	absTarget, err := filepath.Abs(filepath.Join(absBase, filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	relCheck, err := filepath.Rel(absBase, absTarget)
	if err != nil || filepath.IsAbs(relCheck) || relCheck == ".." ||
		strings.HasPrefix(relCheck, ".."+string(os.PathSeparator)) {
		return "", fmt.Errorf("path %q escapes base directory", rel)
	}
	if realBase, err := evalExistingSymlinks(absBase); err == nil {
		realTarget, err := evalExistingSymlinks(absTarget)
		if err != nil {
			return "", fmt.Errorf("path %q escapes base directory via symlink: %w", rel, err)
		}
		realRel, err := filepath.Rel(realBase, realTarget)
		if err != nil || filepath.IsAbs(realRel) || realRel == ".." ||
			strings.HasPrefix(realRel, ".."+string(os.PathSeparator)) {
			return "", fmt.Errorf("path %q escapes base directory via symlink", rel)
		}
	}
	return absTarget, nil
}

func mergeProfileConfig(m Manifest, p Profile) Manifest {
	if len(p.Config) == 0 {
		return m
	}
	override, ok := p.Config[m.Name].(map[string]any)
	if !ok || len(override) == 0 {
		return m
	}
	merged := make(map[string]any, len(m.Config)+len(override))
	for k, v := range m.Config {
		merged[k] = v
	}
	for k, v := range override {
		merged[k] = v
	}
	m.Config = merged
	return m
}

// HomeDir is the plugin home: $HARNESS2_HOME, else <cwd>/.harness2 if it exists,
// else <config.Root()>/.harness2 if it exists, else <cwd>/.harness2.
func HomeDir() string {
	if v := os.Getenv("HARNESS2_HOME"); v != "" {
		return v
	}
	cwd, err := os.Getwd()
	if err == nil {
		cwdHome := filepath.Join(cwd, ".harness2")
		if _, err := os.Stat(cwdHome); err == nil {
			return cwdHome
		}
		rootHome := filepath.Join(config.Root(), ".harness2")
		if _, err := os.Stat(rootHome); err == nil {
			return rootHome
		}
		return cwdHome
	}
	rootHome := filepath.Join(config.Root(), ".harness2")
	if _, err := os.Stat(rootHome); err == nil {
		return rootHome
	}
	return ".harness2"
}

// PluginsDir is where external plugin directories live.
func PluginsDir() string { return filepath.Join(HomeDir(), "plugins") }

// ProfilesDir is where profile JSON files live.
func ProfilesDir() string { return filepath.Join(HomeDir(), "profiles") }

// LoadProfile reads a profile by name from ProfilesDir, or returns the default
// profile (every plugin in PluginsDir) when the name is empty.
func LoadProfile(name string) (Profile, error) {
	if name == "" {
		return Profile{Name: "default", Plugins: []string{"*"}}, nil
	}
	if err := validateName("profile", name); err != nil {
		return Profile{}, err
	}
	target, err := resolveContainedPath(ProfilesDir(), name+".json")
	if err != nil {
		return Profile{}, err
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return Profile{}, fmt.Errorf("profile %q not found: %w", name, err)
	}
	var p Profile
	if err := json.Unmarshal(stripUTF8BOM(data), &p); err != nil {
		return Profile{}, fmt.Errorf("profile %q is not valid JSON: %w", name, err)
	}
	if p.Name == "" {
		p.Name = name
	} else if p.Name != name {
		return Profile{}, fmt.Errorf("profile %q name mismatch: manifest declares %q", name, p.Name)
	}
	if err := validateName("profile", p.Name); err != nil {
		return Profile{}, err
	}
	return p, nil
}

// SaveProfile writes a profile to ProfilesDir.
func SaveProfile(p Profile) error {
	if p.Name == "" {
		return fmt.Errorf("profile needs a name")
	}
	if err := validateName("profile", p.Name); err != nil {
		return err
	}
	dir := ProfilesDir()
	target, err := resolveContainedPath(dir, p.Name+".json")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(target, append(data, '\n'), 0o644)
}

// ListProfiles lists the saved profile names.
func ListProfiles() []string {
	entries, err := os.ReadDir(ProfilesDir())
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && filepath.Ext(e.Name()) == ".json" {
			out = append(out, e.Name()[:len(e.Name())-5])
		}
	}
	sort.Strings(out)
	return out
}

// DiscoverProfile reads the manifests referenced by a profile without spawning
// any external plugin subprocesses. Per-plugin overrides from p.Config[name]
// are merged into the returned manifests.
func DiscoverProfile(p Profile) ([]Manifest, error) {
	var out []Manifest
	seen := make(map[string]bool)
	pluginsRoot := PluginsDir()
	for _, entry := range p.Plugins {
		if entry == "*" {
			ms, err := DiscoverDir(pluginsRoot)
			for _, m := range ms {
				if seen[m.Name] {
					continue
				}
				seen[m.Name] = true
				out = append(out, mergeProfileConfig(m, p))
			}
			if err != nil {
				return out, err
			}
			continue
		}
		dir, err := resolveContainedPath(pluginsRoot, entry)
		if err != nil {
			return out, fmt.Errorf("plugin %q: %w", entry, err)
		}
		m, err := ReadManifest(dir)
		if err != nil {
			return out, fmt.Errorf("plugin %q: %w", entry, err)
		}
		if seen[m.Name] {
			continue
		}
		seen[m.Name] = true
		out = append(out, mergeProfileConfig(m, p))
	}
	return out, nil
}

// LoadProfileLazy discovers and registers the external plugins a profile names
// along with their hook subscriptions, without spawning subprocesses until
// Tools, CallTool, or a subscribed hook invokes them.
func (r *Registry) LoadProfileLazy(p Profile) ([]string, error) {
	manifests, err := DiscoverProfile(p)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, m := range manifests {
		if err := r.registerExternalLazy(m, p.Env); err != nil {
			return names, fmt.Errorf("plugin %q: %w", m.Name, err)
		}
		names = append(names, m.Name)
	}
	return names, nil
}

// LoadProfilePlugins eagerly loads and starts the external plugins a profile
// names. A "*" entry means every plugin directory under PluginsDir.
func (r *Registry) LoadProfilePlugins(p Profile) ([]string, error) {
	var names []string
	pluginsRoot := PluginsDir()
	for _, entry := range p.Plugins {
		if entry == "*" {
			ms, err := DiscoverDir(pluginsRoot)
			if err != nil {
				return names, err
			}
			for _, m := range ms {
				m = mergeProfileConfig(m, p)
				if err := r.loadExternalWithEnv(m, p.Env); err != nil {
					return names, fmt.Errorf("plugin %s: %w", m.Name, err)
				}
				names = append(names, m.Name)
			}
			continue
		}
		dir, err := resolveContainedPath(pluginsRoot, entry)
		if err != nil {
			return names, fmt.Errorf("plugin %q: %w", entry, err)
		}
		m, err := ReadManifest(dir)
		if err != nil {
			return names, fmt.Errorf("plugin %q: %w", entry, err)
		}
		m = mergeProfileConfig(m, p)
		if err := r.loadExternalWithEnv(m, p.Env); err != nil {
			return names, fmt.Errorf("plugin %q: %w", entry, err)
		}
		names = append(names, m.Name)
	}
	return names, nil
}

// InstallBundle copies a bundle directory (manifest + plugin dirs) or a single
// plugin directory (holding plugin.json with no bundle.json) into the plugin
// home atomically via a staging directory. This is the dsh "plugin add"
// analogue; LoadDir later discovers the installed plugin.json directories.
func (r *Registry) InstallBundle(srcDir string) (Bundle, error) {
	bundlePath := filepath.Join(srcDir, "bundle.json")
	if _, statErr := os.Stat(bundlePath); errors.Is(statErr, os.ErrNotExist) {
		if _, pErr := os.Stat(filepath.Join(srcDir, "plugin.json")); pErr == nil {
			return installSinglePlugin(srcDir)
		}
	}
	b, err := readBundle(bundlePath)
	if err != nil {
		return Bundle{}, fmt.Errorf("no usable bundle.json in %s: %w", srcDir, err)
	}
	if len(b.Plugins) == 0 {
		return Bundle{}, fmt.Errorf("bundle %q lists no plugins", b.Name)
	}
	pluginsRoot := PluginsDir()
	if err := os.MkdirAll(pluginsRoot, 0o755); err != nil {
		return Bundle{}, err
	}
	if err := validateName("bundle", b.Name); err != nil {
		return Bundle{}, err
	}
	dest, err := resolveContainedPath(pluginsRoot, b.Name)
	if err != nil {
		return Bundle{}, err
	}
	stage, err := os.MkdirTemp(pluginsRoot, ".install-*")
	if err != nil {
		return Bundle{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(stage)
		}
	}()

	for _, rel := range b.Plugins {
		src, err := resolveContainedPath(srcDir, rel)
		if err != nil {
			return Bundle{}, fmt.Errorf("bundle %q: %w", b.Name, err)
		}
		if _, err := os.Stat(filepath.Join(src, "plugin.json")); err != nil {
			return Bundle{}, fmt.Errorf("bundle %q: plugin dir %q has no plugin.json", b.Name, rel)
		}
		dst, err := resolveContainedPath(stage, rel)
		if err != nil {
			return Bundle{}, fmt.Errorf("bundle %q: %w", b.Name, err)
		}
		if err := copyDir(src, dst); err != nil {
			return Bundle{}, err
		}
	}
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return Bundle{}, err
	}
	if err := os.WriteFile(filepath.Join(stage, "bundle.json"), append(data, '\n'), 0o644); err != nil {
		return Bundle{}, err
	}
	if err := atomicReplaceDir(stage, dest); err != nil {
		return Bundle{}, err
	}
	committed = true
	return b, nil
}

func installSinglePlugin(srcDir string) (Bundle, error) {
	m, err := ReadManifest(srcDir)
	if err != nil {
		return Bundle{}, fmt.Errorf("no usable plugin.json in %s: %w", srcDir, err)
	}
	pluginsRoot := PluginsDir()
	if err := os.MkdirAll(pluginsRoot, 0o755); err != nil {
		return Bundle{}, err
	}
	dest, err := resolveContainedPath(pluginsRoot, m.Name)
	if err != nil {
		return Bundle{}, err
	}
	stage, err := os.MkdirTemp(pluginsRoot, ".install-*")
	if err != nil {
		return Bundle{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(stage)
		}
	}()
	if err := copyDir(srcDir, stage); err != nil {
		return Bundle{}, err
	}
	if err := atomicReplaceDir(stage, dest); err != nil {
		return Bundle{}, err
	}
	committed = true
	return Bundle{
		Name:        m.Name,
		Version:     m.Version,
		Description: m.Description,
		Plugins:     []string{"."},
	}, nil
}

func atomicReplaceDir(stage, dest string) error {
	var backup string
	if _, err := os.Stat(dest); err == nil {
		parent := filepath.Dir(dest)
		tmp, err := os.CreateTemp(parent, ".backup-*")
		if err != nil {
			return err
		}
		backup = tmp.Name()
		_ = tmp.Close()
		_ = os.Remove(backup)
		if err := os.Rename(dest, backup); err != nil {
			return err
		}
	}
	if err := os.Rename(stage, dest); err != nil {
		if backup != "" {
			_ = os.Rename(backup, dest)
		}
		return err
	}
	if backup != "" {
		_ = os.RemoveAll(backup)
	}
	return nil
}

func copyDir(src, dst string) error {
	absSrc, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	return filepath.WalkDir(absSrc, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(absSrc, p)
		if err != nil {
			return err
		}
		t := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			realTarget, err := filepath.EvalSymlinks(p)
			if err != nil {
				return fmt.Errorf("symlink %q: %w", p, err)
			}
			realBase, err := filepath.EvalSymlinks(absSrc)
			if err != nil {
				return err
			}
			if check, err := filepath.Rel(realBase, realTarget); err != nil || filepath.IsAbs(check) || check == ".." ||
				strings.HasPrefix(check, ".."+string(os.PathSeparator)) {
				return fmt.Errorf("symlink %q escapes source directory", p)
			}
			return nil
		}
		if d.IsDir() {
			perm := info.Mode().Perm()
			if perm == 0 {
				perm = 0o755
			}
			return os.MkdirAll(t, perm|0o700)
		}
		if err := os.MkdirAll(filepath.Dir(t), 0o755); err != nil {
			return err
		}
		perm := info.Mode().Perm()
		if perm == 0 {
			perm = 0o644
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(t, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			_ = out.Close()
			return err
		}
		if err := out.Close(); err != nil {
			return err
		}
		return os.Chmod(t, perm)
	})
}
