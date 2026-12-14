package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// upsertEnv sets keys in the env file at path: an existing KEY= (or
// export KEY=) line is replaced in place, new keys are appended, every other
// line is kept byte for byte. The file is replaced atomically and is 0600.
func upsertEnv(path string, kv map[string]string) error {
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	content := string(b)
	hadNewline := strings.HasSuffix(content, "\n")
	var lines []string
	if content != "" {
		lines = strings.Split(strings.TrimSuffix(content, "\n"), "\n")
	}
	done := map[string]bool{}
	for i, line := range lines {
		key, _, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "export "), "=")
		key = strings.TrimSpace(key)
		if v, want := kv[key]; ok && want {
			lines[i] = key + "=" + v
			done[key] = true
		}
	}
	var added []string
	for k := range kv {
		if !done[k] {
			added = append(added, k)
		}
	}
	slices.Sort(added)
	for _, k := range added {
		lines = append(lines, k+"="+kv[k])
	}
	text := strings.Join(lines, "\n")
	if len(added) > 0 || hadNewline {
		text += "\n"
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".env-seed-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(text); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
