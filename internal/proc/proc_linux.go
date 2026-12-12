//go:build linux

package proc

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func ReadCmdline(pid int) []string {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil || len(data) == 0 {
		return nil
	}
	rawParts := bytes.Split(data, []byte{0})
	parts := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		parts = append(parts, string(p))
	}
	for len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

func ReadCwd(pid int) string {
	target, err := os.Readlink(fmt.Sprintf("/proc/%d/cwd", pid))
	if err != nil || target == "" {
		return ""
	}
	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return target
	}
	return resolved
}

func ReadChildPIDs(pid int) []int {
	entries, err := os.ReadDir(fmt.Sprintf("/proc/%d/task", pid))
	if err != nil {
		return nil
	}
	var children []int
	for _, entry := range entries {
		data, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%s/children", pid, entry.Name()))
		if err != nil {
			continue
		}
		for _, tok := range strings.Fields(string(data)) {
			if n, err := strconv.Atoi(tok); err == nil && n > 0 {
				children = append(children, n)
			}
		}
	}
	return children
}
