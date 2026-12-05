// Package envfile is a tiny, dependency-free .env reader: just enough to
// satisfy "адреса API и токен должны задаваться настройкой" without
// pulling in a third-party module for a handful of KEY=value lines.
package envfile

import (
	"os"
	"strings"
)

// Parse reads KEY=VALUE pairs, one per line. Blank lines and lines whose
// first non-space character is '#' are ignored. Values may be wrapped in
// single or double quotes (stripped); everything after the first '=' is
// the value verbatim otherwise, so tokens containing '=' (JWTs, base64)
// are not truncated.
func Parse(data []byte) (map[string]string, error) {
	out := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.Index(line, "=")
		if idx < 0 {
			continue // not a KEY=VALUE line; ignore rather than fail the whole file
		}
		key := strings.TrimSpace(line[:idx])
		val := strings.TrimSpace(line[idx+1:])
		if len(val) >= 2 {
			if (val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'') {
				val = val[1 : len(val)-1]
			}
		}
		if key == "" {
			continue
		}
		out[key] = val
	}
	return out, nil
}

// Load reads and parses the .env file at path. A missing file is not an
// error — it just means there is nothing to supplement the real
// environment with — and returns an empty map.
func Load(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	return Parse(data)
}

// Lookup builds a config.Lookup-shaped function (see internal/config) that
// checks the real process environment first and falls back to the given
// .env-sourced map. The real environment always wins, so a deployment can
// override any .env value without editing the file.
func Lookup(fileValues map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		if v, ok := os.LookupEnv(key); ok {
			return v, true
		}
		v, ok := fileValues[key]
		return v, ok
	}
}
