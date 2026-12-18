package hooks

import "strings"

// kongBool reads the value of a `--flag=VALUE` bool flag the way Kong's
// boolMapper does: case-insensitive true, 1, yes or false, 0, no. ok is false
// for any other value, which Kong rejects (failing the CLI). This is not
// strconv.ParseBool, which rejects yes/no and accepts t/f.
func kongBool(v string) (value, ok bool) {
	switch strings.ToLower(v) {
	case "true", "1", "yes":
		return true, true
	case "false", "0", "no":
		return false, true
	}
	return false, false
}
