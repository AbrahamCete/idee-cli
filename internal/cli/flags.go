package cli

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/AbrahamCete/idee-cli/internal/idee"
	"github.com/AbrahamCete/idee-cli/internal/safe"
)

const maxTimeout = 10 * time.Minute

func usagef(format string, args ...any) error {
	return &idee.ValidationError{Message: fmt.Sprintf(format, args...)}
}

// options holds the parsed flags of one command. Values keep their literal text so that
// numbers can be validated exactly.
type options struct {
	command string
	values  map[string]string
	human   bool
	timeout time.Duration
}

func (o options) has(name string) bool { _, ok := o.values[name]; return ok }

func (o options) integer(name string, def int) (int, error) {
	raw, ok := o.values[name]
	if !ok {
		return def, nil
	}
	return parseStrictBase10Int(raw, name)
}

// parseOptions parses "--name value", "--name=value", and "--human". Every flag may appear
// once, no command takes positional arguments, and negative numbers are accepted as values.
func parseOptions(command string, args []string, allowed ...string) (options, error) {
	o := options{command: command, values: map[string]string{}, timeout: idee.DefaultTimeout}
	known := map[string]bool{"timeout": true}
	for _, n := range allowed {
		known[n] = true
	}
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" && i == len(args)-1 {
			break
		}
		if !strings.HasPrefix(tok, "-") || strings.Trim(tok, "-") == "" {
			return o, usagef("unexpected positional argument %s for %s", safe.QuoteInput(tok), command)
		}
		name := strings.TrimPrefix(strings.TrimPrefix(tok, "-"), "-")
		value, inline := "", false
		if eq := strings.IndexByte(name, '='); eq >= 0 {
			name, value, inline = name[:eq], name[eq+1:], true
		}
		if name != "human" && !known[name] {
			return o, usagef("unknown flag %s for %s", safe.QuoteInput("--"+name), command)
		}
		if seen[name] {
			return o, usagef("duplicate flag --%s", name)
		}
		seen[name] = true
		if name == "human" {
			o.human = true
			if inline {
				v, err := strconv.ParseBool(value)
				if err != nil {
					return o, usagef("invalid boolean value for --human")
				}
				o.human = v
			}
			continue
		}
		if !inline {
			if i+1 >= len(args) {
				return o, usagef("flag --%s requires a value", name)
			}
			next := args[i+1]
			if strings.HasPrefix(next, "-") && !startsNegativeNumber(next) {
				return o, usagef("flag --%s requires a value (use --%s=<value> for a literal leading dash)", name, name)
			}
			value = next
			i++
		}
		if safe.IsEffectivelyEmpty(value) {
			return o, usagef("--%s must not be empty", name)
		}
		if safe.HasInvalidInput(value) {
			return o, usagef("--%s contains invalid UTF-8, control, BiDi, or invisible characters", name)
		}
		o.values[name] = value
	}
	if raw, ok := o.values["timeout"]; ok {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return o, usagef("invalid --timeout: use a duration such as 30s")
		}
		if d <= 0 || d > maxTimeout {
			return o, usagef("--timeout must be greater than 0 and at most %s", maxTimeout)
		}
		o.timeout = d
	}
	return o, nil
}

// wantsHelp reports whether -h or --help appears among a command's arguments.
func wantsHelp(args []string) bool {
	for _, tok := range args {
		if tok == "--" {
			return false
		}
		if tok == "-h" || tok == "--help" {
			return true
		}
	}
	return false
}

func startsNegativeNumber(s string) bool {
	return len(s) > 1 && s[0] == '-' && (s[1] == '.' || (s[1] >= '0' && s[1] <= '9'))
}

func parseStrictBase10Int(raw, name string) (int, error) {
	v, err := strconv.Atoi(raw)
	if err != nil || strconv.Itoa(v) != raw {
		return 0, usagef("invalid --%s: expected a base-10 integer", name)
	}
	return v, nil
}

// EffectiveHumanFlag reports whether an error should be rendered for humans, even when the
// arguments did not parse.
func EffectiveHumanFlag(args []string) bool {
	human := false
	for _, tok := range args {
		if tok == "--" {
			break
		}
		if tok == "--human" || tok == "-human" {
			human = true
			continue
		}
		if name, val, ok := strings.Cut(tok, "="); ok && (name == "--human" || name == "-human") {
			if v, err := strconv.ParseBool(val); err == nil {
				human = v
			}
		}
	}
	return human
}
