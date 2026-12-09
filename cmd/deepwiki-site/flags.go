package main

import (
	"fmt"
	"strconv"
	"strings"
)

type flagKind int

const (
	flagBool flagKind = iota
	flagString
	flagInt
)

type flagSpec struct {
	long      string
	short     string
	kind      flagKind
	boolVal   *bool
	stringVal *string
	intVal    *int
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
			consumed, err := applyFlagValue(cmd, typed, spec, val, hasEq, rawArgs, i)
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
			if _, err := applyFlagValue(cmd, typed, spec, val, true, rawArgs, i); err != nil {
				return nil, false, err
			}
			continue
		}

		if len(rest) == 1 {
			spec, ok := byShort[rest]
			if !ok {
				return nil, false, &usageError{msg: fmt.Sprintf("unknown flag %s", arg), command: cmd}
			}
			consumed, err := applyFlagValue(cmd, arg, spec, "", false, rawArgs, i)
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
			if !ok || spec.kind != flagBool {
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
			spec := byShort[string(r)]
			*spec.boolVal = true
		}
	}
	return positional, false, nil
}

func applyFlagValue(cmd, typed string, spec flagSpec, eqVal string, hasEq bool, rawArgs []string, idx int) (int, error) {
	switch spec.kind {
	case flagBool:
		if !hasEq {
			*spec.boolVal = true
			return 0, nil
		}
		b, err := strconv.ParseBool(eqVal)
		if err != nil {
			return 0, &usageError{msg: fmt.Sprintf("invalid value %q for flag %s", eqVal, typed), command: cmd}
		}
		*spec.boolVal = b
		return 0, nil
	case flagString:
		if hasEq {
			*spec.stringVal = eqVal
			return 0, nil
		}
		if idx+1 >= len(rawArgs) {
			return 0, &usageError{msg: fmt.Sprintf("flag %s requires a value", typed), command: cmd}
		}
		*spec.stringVal = rawArgs[idx+1]
		return 1, nil
	case flagInt:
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
		*spec.intVal = n
		return consumed, nil
	default:
		return 0, &usageError{msg: fmt.Sprintf("unknown flag %s", typed), command: cmd}
	}
}
