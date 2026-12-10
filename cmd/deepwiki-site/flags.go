package main

import (
	"fmt"
	"strconv"
	"strings"
)

type flagValue interface {
	isBool() bool
	setBoolTrue()
	apply(cmd, typed, eqVal string, hasEq bool, rawArgs []string, idx int) (int, error)
}

type boolFlag struct{ dst *bool }

func (f boolFlag) isBool() bool { return true }
func (f boolFlag) setBoolTrue() { *f.dst = true }
func (f boolFlag) apply(cmd, typed, eqVal string, hasEq bool, _ []string, _ int) (int, error) {
	if !hasEq {
		*f.dst = true
		return 0, nil
	}
	b, err := strconv.ParseBool(eqVal)
	if err != nil {
		return 0, &usageError{msg: fmt.Sprintf("invalid value %q for flag %s", eqVal, typed), command: cmd}
	}
	*f.dst = b
	return 0, nil
}

type stringFlag struct{ dst *string }

func (f stringFlag) isBool() bool { return false }
func (f stringFlag) setBoolTrue() {}
func (f stringFlag) apply(cmd, typed, eqVal string, hasEq bool, rawArgs []string, idx int) (int, error) {
	if hasEq {
		*f.dst = eqVal
		return 0, nil
	}
	if idx+1 >= len(rawArgs) {
		return 0, &usageError{msg: fmt.Sprintf("flag %s requires a value", typed), command: cmd}
	}
	*f.dst = rawArgs[idx+1]
	return 1, nil
}

type intFlag struct{ dst *int }

func (f intFlag) isBool() bool { return false }
func (f intFlag) setBoolTrue() {}
func (f intFlag) apply(cmd, typed, eqVal string, hasEq bool, rawArgs []string, idx int) (int, error) {
	val := eqVal
	consumed := 0
	if !hasEq {
		if idx+1 >= len(rawArgs) {
			return 0, &usageError{msg: fmt.Sprintf("flag %s requires a value", typed), command: cmd}
		}
		val = rawArgs[idx+1]
		consumed = 1
	}
	n, err := strconv.Atoi(val)
	if err != nil {
		return 0, &usageError{msg: fmt.Sprintf("invalid value %q for flag %s", val, typed), command: cmd}
	}
	*f.dst = n
	return consumed, nil
}

type flagSpec struct {
	long  string
	short string
	value flagValue
}

func parseCommandFlags(cmd string, specs []flagSpec, rawArgs []string) ([]string, bool, error) {
	byLong := make(map[string]flagSpec, len(specs))
	byShort := make(map[string]flagSpec, len(specs))
	for _, s := range specs {
		if s.long != "" {
			byLong[s.long] = s
		}
		if s.short != "" {
			byShort[s.short] = s
		}
	}

	var positional []string
	for i := 0; i < len(rawArgs); i++ {
		arg := rawArgs[i]
		if arg == "--" {
			positional = append(positional, rawArgs[i+1:]...)
			break
		}
		if arg == "-h" || arg == "--help" {
			return nil, true, nil
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positional = append(positional, arg)
			continue
		}

		if strings.HasPrefix(arg, "--") {
			name, val, hasEq := strings.Cut(arg[2:], "=")
			typed := "--" + name
			spec, ok := byLong[name]
			if !ok {
				return nil, false, &usageError{msg: fmt.Sprintf("unknown flag %s", typed), command: cmd}
			}
			consumed, err := spec.value.apply(cmd, typed, val, hasEq, rawArgs, i)
			if err != nil {
				return nil, false, err
			}
			i += consumed
			continue
		}

		// Single-dash token.
		rest := arg[1:]
		if name, val, hasEq := strings.Cut(rest, "="); hasEq {
			typed := "-" + name
			if len(name) != 1 {
				return nil, false, &usageError{msg: fmt.Sprintf("unknown flag %s", typed), command: cmd}
			}
			spec, ok := byShort[name]
			if !ok {
				return nil, false, &usageError{msg: fmt.Sprintf("unknown flag %s", typed), command: cmd}
			}
			if _, err := spec.value.apply(cmd, typed, val, true, rawArgs, i); err != nil {
				return nil, false, err
			}
			continue
		}

		if len(rest) == 1 {
			spec, ok := byShort[rest]
			if !ok {
				return nil, false, &usageError{msg: fmt.Sprintf("unknown flag %s", arg), command: cmd}
			}
			consumed, err := spec.value.apply(cmd, arg, "", false, rawArgs, i)
			if err != nil {
				return nil, false, err
			}
			i += consumed
			continue
		}

		// Multi-character single-dash token: only allowed when every rune is a known short boolean flag (or 'h').
		allShortBools := true
		hasHelp := false
		for _, r := range rest {
			ch := string(r)
			if ch == "h" {
				hasHelp = true
				continue
			}
			spec, ok := byShort[ch]
			if !ok || !spec.value.isBool() {
				allShortBools = false
				break
			}
		}
		if !allShortBools {
			return nil, false, &usageError{msg: fmt.Sprintf("unknown flag %s", arg), command: cmd}
		}
		if hasHelp {
			return nil, true, nil
		}
		for _, r := range rest {
			byShort[string(r)].value.setBoolTrue()
		}
	}
	return positional, false, nil
}
