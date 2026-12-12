package proc

import (
	"path/filepath"
	"strings"
)

func parseAttachPositional(args []string) string {
	positionalOnly := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if positionalOnly {
			return arg
		}
		switch {
		case arg == "--":
			positionalOnly = true
		case arg == "--observe" || arg == "-h" || arg == "--help":
			continue
		case arg == "--history":
			i++
		case strings.HasPrefix(arg, "--history="):
			continue
		case strings.HasPrefix(arg, "-"):
			continue
		default:
			return arg
		}
	}
	return ""
}

// ExtractHCAttachTarget extracts the herdr-core terminal address or name from a process argv.
func ExtractHCAttachTarget(cmdline []string) string {
	if len(cmdline) == 0 {
		return ""
	}
	first := filepath.Base(cmdline[0])
	second := ""
	if len(cmdline) > 1 {
		second = filepath.Base(cmdline[1])
	}

	if first == "hc-rex-attach" {
		return parseAttachPositional(cmdline[1:])
	}
	if second == "hc-rex-attach" {
		return parseAttachPositional(cmdline[2:])
	}

	if first == "hc-rex" && len(cmdline) > 2 && cmdline[1] == "attach" {
		return parseAttachPositional(cmdline[2:])
	}
	if second == "hc-rex" && len(cmdline) > 3 && cmdline[2] == "attach" {
		return parseAttachPositional(cmdline[3:])
	}

	if first == "hc" {
		for i := 1; i < len(cmdline); i++ {
			arg := cmdline[i]
			if arg == "--session" || arg == "--socket" || arg == "-s" {
				i++
				continue
			}
			if strings.HasPrefix(arg, "-") {
				continue
			}
			if arg == "attach" {
				return parseAttachPositional(cmdline[i+1:])
			}
			return ""
		}
	}
	return ""
}
