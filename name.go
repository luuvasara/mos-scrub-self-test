package main

import (
	_ "embed"
	"strings"
)

//go:embed name.sh
var nameFile string

// nameValue reads one assignment of name.sh.
func nameValue(key string) string {
	for _, line := range strings.Split(nameFile, "\n") {
		if v, ok := strings.CutPrefix(line, key+"="); ok {
			return strings.Trim(strings.TrimSpace(v), `"`)
		}
	}
	return ""
}

var (
	slug    = nameValue("NAME")
	title   = nameValue("TITLE")
	command = "mos-" + slug
)
