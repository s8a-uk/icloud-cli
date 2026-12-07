package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
)

// ParseResult is the output of parsing os.Args[1:] against a root command tree.
type ParseResult struct {
	Invocation *Invocation
	Help       bool
}

// Parse resolves the command path, flags, and positional arguments according to strict CLI rules:
//   - Long flags use --name (value via --name value or --name=value)
//   - Short flags use -h, -q, -v (no bundling like -qv)
//   - Bool flags take no value (--flag=false is a usage error)
//   - -- ends flag parsing
func Parse(root *Command, args []string) (*ParseResult, error) {
	globals := GlobalFlags()
	globalByLong, globalByShort := indexFlags(globals)

	inv := &Invocation{
		Command:     root,
		Path:        []string{root.Name},
		Flags:       map[string]string{},
		BoolFlags:   map[string]bool{},
		GlobalFlags: map[string]string{},
		GlobalBools: map[string]bool{},
	}
	for _, f := range globals {
		if f.Default != "" {
			inv.GlobalFlags[f.Name] = f.Default
		}
	}

	cur := root
	localByLong, localByShort := indexFlags(cur.Flags)
	applyDefaults := func(c *Command) {
		for _, f := range c.Flags {
			if f.Default != "" {
				if _, exists := inv.Flags[f.Name]; !exists {
					inv.Flags[f.Name] = f.Default
				}
			}
		}
	}
	applyDefaults(cur)

	endOfFlags := false
	for i := 0; i < len(args); i++ {
		tok := args[i]

		if !endOfFlags && tok == "--" {
			endOfFlags = true
			continue
		}

		if !endOfFlags && strings.HasPrefix(tok, "-") && tok != "-" {
			if strings.HasPrefix(tok, "--") {
				name, hasEq, eqVal := splitLongFlag(tok[2:])
				if len(name) <= 1 {
					return nil, apperr.Usage("invalid_flag", fmt.Sprintf("invalid long flag %q", tok))
				}
				f, isGlobal, ok := lookupFlag(name, localByLong, globalByLong)
				if !ok {
					return nil, apperr.Usage("unknown_flag", fmt.Sprintf("unknown flag --%s", name))
				}
				if f.Type == FlagBool {
					if hasEq {
						return nil, apperr.Usage("invalid_flag_value", fmt.Sprintf("boolean flag --%s does not accept a value", f.Name))
					}
					setBool(inv, f.Name, isGlobal)
					continue
				}
				var val string
				if hasEq {
					val = eqVal
				} else {
					if i+1 >= len(args) {
						return nil, apperr.Usage("missing_flag_value", fmt.Sprintf("flag --%s requires a value", f.Name))
					}
					i++
					val = args[i]
				}
				if err := validateEnum(f, val); err != nil {
					return nil, err
				}
				setString(inv, f.Name, val, isGlobal)
				continue
			}

			// Single-dash short flag: no bundling, no single-dash long flags.
			short := tok[1:]
			if len(short) != 1 {
				return nil, apperr.Usage("invalid_flag", fmt.Sprintf("invalid flag %q (use -- for long flags; short flag bundling is not supported)", tok))
			}
			f, isGlobal, ok := lookupFlag(short, localByShort, globalByShort)
			if !ok {
				return nil, apperr.Usage("unknown_flag", fmt.Sprintf("unknown flag -%s", short))
			}
			if f.Type == FlagBool {
				setBool(inv, f.Name, isGlobal)
				continue
			}
			if i+1 >= len(args) {
				return nil, apperr.Usage("missing_flag_value", fmt.Sprintf("flag -%s requires a value", short))
			}
			i++
			val := args[i]
			if err := validateEnum(f, val); err != nil {
				return nil, err
			}
			setString(inv, f.Name, val, isGlobal)
			continue
		}

		// Positional token: match subcommand if no positional args collected yet.
		if !endOfFlags && len(inv.Args) == 0 && len(cur.Subcommands) > 0 {
			if sub := findSubcommand(cur, tok); sub != nil {
				cur = sub
				inv.Command = cur
				inv.Path = append(inv.Path, cur.Name)
				localByLong, localByShort = indexFlags(cur.Flags)
				applyDefaults(cur)
				continue
			}
			if cur.Run == nil {
				return nil, apperr.Usage("unknown_command", fmt.Sprintf("unknown command %q for %q", tok, strings.Join(inv.Path, " ")))
			}
		}

		inv.Args = append(inv.Args, tok)
	}

	if inv.Bool("help") {
		return &ParseResult{Invocation: inv, Help: true}, nil
	}

	if cur.Run == nil {
		return &ParseResult{Invocation: inv, Help: true}, nil
	}

	if err := validateArgs(cur, inv.Args); err != nil {
		return nil, err
	}

	return &ParseResult{Invocation: inv, Help: false}, nil
}

func indexFlags(flags []Flag) (map[string]Flag, map[string]Flag) {
	byLong := make(map[string]Flag, len(flags))
	byShort := make(map[string]Flag)
	for _, f := range flags {
		byLong[f.Name] = f
		if f.Short != "" {
			byShort[f.Short] = f
		}
	}
	return byLong, byShort
}

func lookupFlag(key string, local, global map[string]Flag) (Flag, bool, bool) {
	if f, ok := local[key]; ok {
		return f, false, true
	}
	if f, ok := global[key]; ok {
		return f, true, true
	}
	return Flag{}, false, false
}

func splitLongFlag(s string) (name string, hasEq bool, val string) {
	if idx := strings.IndexByte(s, '='); idx >= 0 {
		return s[:idx], true, s[idx+1:]
	}
	return s, false, ""
}

func setBool(inv *Invocation, name string, isGlobal bool) {
	if isGlobal {
		inv.GlobalBools[name] = true
	} else {
		inv.BoolFlags[name] = true
	}
}

func setString(inv *Invocation, name, val string, isGlobal bool) {
	if isGlobal {
		inv.GlobalFlags[name] = val
	} else {
		inv.Flags[name] = val
	}
}

func validateEnum(f Flag, val string) error {
	if len(f.Enum) == 0 {
		return nil
	}
	if !slices.Contains(f.Enum, val) {
		return apperr.Usage("invalid_flag_value", fmt.Sprintf("invalid value %q for --%s (allowed: %s)", val, f.Name, strings.Join(f.Enum, ", ")))
	}
	return nil
}

func findSubcommand(c *Command, name string) *Command {
	for _, sub := range c.Subcommands {
		if sub.Name == name {
			return sub
		}
	}
	return nil
}

func validateArgs(c *Command, got []string) error {
	required := 0
	variadic := false
	for _, a := range c.Args {
		if a.Required {
			required++
		}
		if a.Variadic {
			variadic = true
		}
	}
	if len(got) < required {
		return apperr.Usage("missing_argument", fmt.Sprintf("expected at least %d argument(s), got %d", required, len(got)))
	}
	if !variadic && len(got) > len(c.Args) {
		return apperr.Usage("too_many_arguments", fmt.Sprintf("expected at most %d argument(s), got %d", len(c.Args), len(got)))
	}
	return nil
}
