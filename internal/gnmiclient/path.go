package gnmiclient

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
)

// ParsePath turns a path written as "/interface[name=ethernet-1/1]/admin-state" into a
// gNMI path. A slash inside a key value does not split the path. Inside a key value a
// backslash escapes the next character, which is how a "]" is written.
func ParsePath(path string) (*gpb.Path, error) {
	if !strings.HasPrefix(path, "/") {
		return nil, fmt.Errorf("path %q does not start with a slash", path)
	}

	parsed := &gpb.Path{}
	rest := path[1:]
	for rest != "" {
		elem, tail, err := parseElem(rest)
		if err != nil {
			return nil, fmt.Errorf("path %q: %w", path, err)
		}
		parsed.Elem = append(parsed.Elem, elem)
		rest = tail
	}
	return parsed, nil
}

// parseElem reads one element from the start of s and returns what follows it.
func parseElem(s string) (*gpb.PathElem, string, error) {
	end := strings.IndexAny(s, "/[")
	if end == -1 {
		end = len(s)
	}
	if end == 0 {
		return nil, "", errors.New("empty element")
	}

	elem := &gpb.PathElem{Name: s[:end]}
	s = s[end:]

	for strings.HasPrefix(s, "[") {
		key, value, tail, err := parseKey(s[1:])
		if err != nil {
			return nil, "", fmt.Errorf("element %q: %w", elem.Name, err)
		}
		if elem.Key == nil {
			elem.Key = make(map[string]string)
		}
		elem.Key[key] = value
		s = tail
	}

	switch {
	case s == "":
		return elem, "", nil
	case s == "/":
		return nil, "", errors.New("trailing slash")
	case strings.HasPrefix(s, "/"):
		return elem, s[1:], nil
	default:
		return nil, "", fmt.Errorf("unexpected %q after element %q", s, elem.Name)
	}
}

// parseKey reads "key=value]" from the start of s and returns what follows the bracket.
func parseKey(s string) (key, value, tail string, err error) {
	equals := strings.IndexByte(s, '=')
	if equals <= 0 {
		return "", "", "", errors.New("a key needs the form [name=value]")
	}
	key = s[:equals]

	var b strings.Builder
	for i := equals + 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if i+1 == len(s) {
				return "", "", "", errors.New("a backslash ends the path")
			}
			i++
			b.WriteByte(s[i])
		case ']':
			return key, b.String(), s[i+1:], nil
		default:
			b.WriteByte(s[i])
		}
	}
	return "", "", "", fmt.Errorf("key %q is not closed", key)
}

// PathString writes a gNMI path the way ParsePath reads it. Keys are written in
// alphabetical order, so two equal paths give the same string.
func PathString(path *gpb.Path) string {
	if len(path.GetElem()) == 0 {
		return "/"
	}

	var b strings.Builder
	for _, elem := range path.GetElem() {
		b.WriteByte('/')
		b.WriteString(elem.GetName())

		keys := make([]string, 0, len(elem.GetKey()))
		for key := range elem.GetKey() {
			keys = append(keys, key)
		}
		sort.Strings(keys)

		for _, key := range keys {
			value := elem.GetKey()[key]
			value = strings.ReplaceAll(value, `\`, `\\`)
			value = strings.ReplaceAll(value, `]`, `\]`)
			fmt.Fprintf(&b, "[%s=%s]", key, value)
		}
	}
	return b.String()
}
