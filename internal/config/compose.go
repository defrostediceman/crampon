package config

import (
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// overrideKey is a dotted path of table and key names, such as image.arch.
var overrideKey = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)

// compose returns the effective configuration document for the file at path:
// the files it extends, merged beneath it, then the overrides on top. It also
// returns every file read, base first, relative to the configuration's
// directory.
//
// A file may name one base with a top-level extends = "base.toml", resolved
// from its own directory and confined to the configuration's directory. When
// merging, tables merge key by key and every other value, arrays of tables
// included, replaces the base's. Relative paths in any of the files are
// relative to the configuration's directory.
func compose(path string, data []byte, overrides []string) ([]byte, []string, error) {
	root := filepath.Dir(path)
	doc, files, err := resolveExtends(root, path, data, map[string]bool{})
	if err != nil {
		return nil, nil, err
	}
	for _, o := range overrides {
		if err := applyOverride(doc, o); err != nil {
			return nil, nil, err
		}
	}
	out, err := toml.Marshal(doc)
	if err != nil {
		return nil, nil, fmt.Errorf("compose configuration: %w", err)
	}
	for i, f := range files {
		if rel, err := filepath.Rel(root, f); err == nil {
			files[i] = rel
		}
	}
	return out, files, nil
}

func resolveExtends(root, path string, data []byte, seen map[string]bool) (map[string]any, []string, error) {
	if seen[path] {
		return nil, nil, fmt.Errorf("%s: extends forms a cycle", filepath.Base(path))
	}
	seen[path] = true
	doc := map[string]any{}
	if err := toml.Unmarshal(data, &doc); err != nil {
		return nil, nil, fmt.Errorf("decode TOML in %s: %w", filepath.Base(path), err)
	}
	ext, ok := doc["extends"]
	if !ok {
		return doc, []string{path}, nil
	}
	delete(doc, "extends")
	name, ok := ext.(string)
	if !ok || name == "" {
		return nil, nil, fmt.Errorf("%s: extends must be a file name", filepath.Base(path))
	}
	full := name
	if !filepath.IsAbs(full) {
		full = filepath.Join(filepath.Dir(path), full)
	}
	f, err := OpenInput(root, full)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: extends: %w", filepath.Base(path), err)
	}
	base, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil {
		return nil, nil, fmt.Errorf("%s: extends: %w", filepath.Base(path), err)
	}
	parent, files, err := resolveExtends(root, filepath.Clean(full), base, seen)
	if err != nil {
		return nil, nil, err
	}
	return merge(parent, doc), append(files, path), nil
}

// extends reports whether a configuration has a top-level extends key; one
// that cannot be decoded is left to the strict decoder to report.
func extends(data []byte) bool {
	var top struct {
		Extends any `toml:"extends"`
	}
	return toml.Unmarshal(data, &top) == nil && top.Extends != nil
}

// merge lays src over dst: tables merge key by key, anything else replaces.
func merge(dst, src map[string]any) map[string]any {
	for k, v := range src {
		if sub, ok := v.(map[string]any); ok {
			if have, ok := dst[k].(map[string]any); ok {
				dst[k] = merge(have, sub)
				continue
			}
		}
		dst[k] = v
	}
	return dst
}

// applyOverride sets one "table.key=value" override. The value is read as a
// TOML value (true, 1000, ["a", "b"], "quoted") and otherwise taken as a
// string, so image.arch=aarch64 needs no quotes.
func applyOverride(doc map[string]any, o string) error {
	key, raw, ok := strings.Cut(o, "=")
	key, raw = strings.TrimSpace(key), strings.TrimSpace(raw)
	if !ok || !overrideKey.MatchString(key) {
		return fmt.Errorf("--set %q: want table.key=value", o)
	}
	var value any = raw
	parsed := map[string]any{}
	if err := toml.Unmarshal([]byte("v = "+raw), &parsed); err == nil {
		value = parsed["v"]
	}
	parts := strings.Split(key, ".")
	table := doc
	for i, p := range parts[:len(parts)-1] {
		next, exists := table[p]
		if !exists {
			sub := map[string]any{}
			table[p], table = sub, sub
			continue
		}
		sub, ok := next.(map[string]any)
		if !ok {
			return fmt.Errorf("--set %s: %s is not a table", key, strings.Join(parts[:i+1], "."))
		}
		table = sub
	}
	table[parts[len(parts)-1]] = value
	return nil
}
