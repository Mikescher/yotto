// Package legacy reads the formats of the systems yotto replaces; used by the tools in cmd/scripts.
package legacy

import (
	"fmt"
	"strings"

	"yotto"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

// Runconf is the part of a youtube-dl-viewer config file that yotto takes over.
type Runconf struct {
	// global defaults; empty if not set
	Display   string
	Order     string
	Width     string
	Videomode string

	Paths []RunconfPath
}

type RunconfPath struct {
	Name               string
	Path               string
	UseFilenameAsTitle bool
	Recursion          int
	Filter             string
	ExtOrder           string

	// per-path overrides; empty if not set
	Display   string
	Order     string
	Width     string
	Videomode string
}

// ParseRunconf reads the file like youtube-dl-viewer does: '#' lines dropped, all lines joined with spaces,
// then split into arguments with shell-like double quotes.
func ParseRunconf(text string) (*Runconf, error) {
	var lines []string
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		lines = append(lines, l)
	}

	rc := &Runconf{}
	for _, arg := range splitArgs(strings.Join(lines, " ")) {
		if !strings.HasPrefix(arg, "--") {
			return nil, exerr.New(yotto.ErrValidation, "runconf: unexpected argument").Str("arg", arg).Build()
		}
		key, value, hasValue := strings.Cut(arg[2:], "=")
		key = strings.ToLower(key)
		if hasValue && len(value) >= 2 && strings.HasPrefix(value, `"`) && strings.HasSuffix(value, `"`) {
			value = value[1 : len(value)-1]
		}

		switch key {
		case "display":
			rc.Display = value
		case "order":
			rc.Order = value
		case "width":
			rc.Width = value
		case "videomode":
			rc.Videomode = value
		case "path":
			p, err := parsePathSpec(value)
			if err != nil {
				return nil, exerr.Wrap(err, "runconf: invalid --path").Int("index", len(rc.Paths)).Build()
			}
			rc.Paths = append(rc.Paths, *p)
		}
	}
	return rc, nil
}

func parsePathSpec(spec string) (*RunconfPath, error) {
	spec = strings.TrimSpace(spec)
	if !strings.HasPrefix(spec, "{") {
		return &RunconfPath{Name: spec, Path: spec, Filter: "*"}, nil
	}

	v, err := parseLaxJSON(spec)
	if err != nil {
		return nil, err
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, exerr.New(yotto.ErrValidation, "runconf: path spec is not an object").Build()
	}

	str := func(k string) string {
		switch x := obj[k].(type) {
		case string:
			return x
		case float64:
			return fmt.Sprint(x)
		}
		return ""
	}

	p := &RunconfPath{
		Path:      str("path"),
		Name:      str("name"),
		Filter:    str("filter"),
		ExtOrder:  str("ext_order"),
		Display:   str("display"),
		Order:     str("order"),
		Width:     str("width"),
		Videomode: str("videomode"),
	}
	if p.Path == "" {
		return nil, exerr.New(yotto.ErrValidation, "runconf: path spec without 'path'").Build()
	}
	if p.Name == "" {
		p.Name = p.Path
	}
	if p.Filter == "" {
		p.Filter = "*"
	}
	if b, ok := obj["use_filename_as_title"].(bool); ok {
		p.UseFilenameAsTitle = b
	}
	if n, ok := obj["recursion"].(float64); ok {
		p.Recursion = int(n)
	}
	return p, nil
}

// splitArgs ports youtube-dl-viewer's Arguments.SplitArgs: '"' toggles quoting and is dropped, '\"' is a literal
// quote, '^^' a literal caret outside quotes.
func splitArgs(cmd string) []string {
	var res []string
	var sb strings.Builder
	quoted, escaped, started, allowCaret := false, false, false, false

	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		switch {
		case c == '^' && !quoted:
			switch {
			case allowCaret:
				sb.WriteByte(c)
				started, escaped, allowCaret = true, false, false
			case i+1 < len(cmd) && cmd[i+1] == '^':
				allowCaret = true
			case i+1 == len(cmd):
				sb.WriteByte(c)
				started, escaped = true, false
			}
		case escaped:
			sb.WriteByte(c)
			started, escaped = true, false
		case c == '"':
			quoted = !quoted
			started = true
		case c == '\\' && i+1 < len(cmd) && cmd[i+1] == '"':
			escaped = true
		case c == ' ' && !quoted:
			if started {
				res = append(res, sb.String())
			}
			sb.Reset()
			started = false
		default:
			sb.WriteByte(c)
			started = true
		}
	}
	if started {
		res = append(res, sb.String())
	}
	return res
}
