package legacy

import (
	"strconv"
	"strings"

	"yotto"

	"git.blackforestbytes.com/BlackForestBytes/goext/exerr"
)

// parseLaxJSON parses the JSON dialect Newtonsoft.Json accepts in the runconf: unquoted keys, single-quoted
// strings and trailing commas. Objects become map[string]any, arrays []any, numbers float64.
func parseLaxJSON(s string) (any, error) {
	p := &laxParser{s: s}
	v, err := p.value()
	if err != nil {
		return nil, err
	}
	p.ws()
	if p.i < len(p.s) {
		return nil, p.err("unexpected trailing content")
	}
	return v, nil
}

type laxParser struct {
	s string
	i int
}

func (p *laxParser) err(msg string) error {
	return exerr.New(yotto.ErrValidation, "runconf: "+msg).Int("offset", p.i).Build()
}

func (p *laxParser) ws() {
	for p.i < len(p.s) {
		switch p.s[p.i] {
		case ' ', '\t', '\r', '\n':
			p.i++
		default:
			return
		}
	}
}

func (p *laxParser) value() (any, error) {
	p.ws()
	if p.i >= len(p.s) {
		return nil, p.err("unexpected end")
	}
	switch c := p.s[p.i]; {
	case c == '{':
		return p.object()
	case c == '[':
		return p.array()
	case c == '"' || c == '\'':
		return p.str()
	default:
		w := p.word()
		switch w {
		case "":
			return nil, p.err("unexpected character " + strconv.Quote(string(c)))
		case "true":
			return true, nil
		case "false":
			return false, nil
		case "null":
			return nil, nil
		}
		f, err := strconv.ParseFloat(w, 64)
		if err != nil {
			return nil, p.err("invalid literal " + strconv.Quote(w))
		}
		return f, nil
	}
}

func (p *laxParser) word() string {
	start := p.i
	for p.i < len(p.s) {
		c := p.s[p.i]
		if c == '_' || c == '-' || c == '+' || c == '.' || c == '$' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			p.i++
			continue
		}
		break
	}
	return p.s[start:p.i]
}

func (p *laxParser) str() (string, error) {
	q := p.s[p.i]
	p.i++
	var sb strings.Builder
	for p.i < len(p.s) {
		c := p.s[p.i]
		switch {
		case c == q:
			p.i++
			return sb.String(), nil
		case c == '\\' && p.i+1 < len(p.s):
			p.i++
			switch e := p.s[p.i]; e {
			case 'n':
				sb.WriteByte('\n')
			case 't':
				sb.WriteByte('\t')
			case 'r':
				sb.WriteByte('\r')
			case 'u':
				if p.i+4 < len(p.s) {
					if r, err := strconv.ParseUint(p.s[p.i+1:p.i+5], 16, 32); err == nil {
						sb.WriteRune(rune(r))
						p.i += 4
						break
					}
				}
				return "", p.err("invalid unicode escape")
			default:
				sb.WriteByte(e)
			}
			p.i++
		default:
			sb.WriteByte(c)
			p.i++
		}
	}
	return "", p.err("unterminated string")
}

func (p *laxParser) object() (map[string]any, error) {
	p.i++
	res := map[string]any{}
	for {
		p.ws()
		if p.i >= len(p.s) {
			return nil, p.err("unterminated object")
		}
		if p.s[p.i] == '}' {
			p.i++
			return res, nil
		}
		var key string
		if c := p.s[p.i]; c == '"' || c == '\'' {
			k, err := p.str()
			if err != nil {
				return nil, err
			}
			key = k
		} else {
			key = p.word()
			if key == "" {
				return nil, p.err("expected key")
			}
		}
		p.ws()
		if p.i >= len(p.s) || p.s[p.i] != ':' {
			return nil, p.err("expected ':' after key " + strconv.Quote(key))
		}
		p.i++
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		res[key] = v
		p.ws()
		if p.i < len(p.s) && p.s[p.i] == ',' {
			p.i++
		}
	}
}

func (p *laxParser) array() ([]any, error) {
	p.i++
	res := []any{}
	for {
		p.ws()
		if p.i >= len(p.s) {
			return nil, p.err("unterminated array")
		}
		if p.s[p.i] == ']' {
			p.i++
			return res, nil
		}
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		res = append(res, v)
		p.ws()
		if p.i < len(p.s) && p.s[p.i] == ',' {
			p.i++
		}
	}
}
