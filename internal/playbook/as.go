package playbook

import (
	"fmt"
	"strings"
)

// Modes for the `as` field.
const (
	// AsModeNone forbids privilege escalation for the step: modules run as the
	// connecting user and any attempt to escalate fails with
	// connector.ErrEscalationForbidden.
	AsModeNone = "none"
	// AsModeInherit explicitly defers to the next layer (playbook `as`, then
	// CLI escalation defaults).
	AsModeInherit = "inherit"
)

// escalationMethods are the privilege escalation methods accepted in `as`.
// Only "sudo" is fully implemented across connectors today; the others are
// validated here so typos fail at parse time instead of mid-run.
var escalationMethods = []string{"sudo", "su", "doas", "runas"}

// AsSpec is the normalized form of the `as` field.
type AsSpec struct {
	Mode     string // "", "none", or "inherit"
	User     string // target user; "" = connecting user
	Escalate *bool  // step declares it needs elevation
	Method   string // escalation method; "" = connector default
}

// ResolvedAs is the effective privilege declaration for a step after merging
// the step-level `as`, the playbook-level `as`, and CLI escalation defaults.
// The executor converts it into a connector.EscalationConfig.
type ResolvedAs struct {
	// Forbidden marks a step that must never escalate (as: none).
	Forbidden bool
	// User is the target identity; "" means the connecting user.
	User string
	// Escalate reports that the step declared it needs elevation.
	Escalate bool
	// Method is the escalation method; "" lets the connector default (sudo).
	Method string
}


// IsValidTargetUser validates a resolved target username so it cannot inject
// shell metacharacters, flags, or whitespace into sudo/shell commands.
func IsValidTargetUser(user string) bool {
	if user == "" || len(user) > 128 {
		return false
	}
	if user[0] == '-' {
		return false
	}
	for _, r := range user {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '_' || r == '-' || r == '.' || r == '$' || r == '@' || r == '\\':
		default:
			return false
		}
	}
	return true
}

func isTemplateUserExpr(s string) bool {
	return strings.HasPrefix(s, "{{") && strings.HasSuffix(s, "}}") && !strings.Contains(s[2:len(s)-2], "{{")
}
// normalizeAs converts the raw `as` YAML value into an AsSpec. It returns
// nil when no privilege declaration is present.
//
// Accepted forms:
//   - map: any of user, escalate, method, mode
//   - "none" / "inherit": mode shorthands
//   - any other string: user shorthand, e.g. `as: deploy` == `as: {user: deploy}`
//
// All fields empty in map form are treated as absent so `as: {}` does not
// mask outer layers.
func normalizeAs(raw any) (*AsSpec, error) {
	switch v := raw.(type) {
	case nil:
		return nil, nil
	case string:
		trimmed := strings.TrimSpace(v)
		switch trimmed {
		case "":
			return nil, nil
		case AsModeNone, AsModeInherit:
			return &AsSpec{Mode: trimmed}, nil
		default:
			if !isTemplateUserExpr(trimmed) && !IsValidTargetUser(trimmed) {
				return nil, fmt.Errorf("invalid target user %q in 'as': contains whitespace or unsafe characters", trimmed)
			}
			// User shorthand: as: <user> is sugar for as: {user: <user>}.
			return &AsSpec{User: trimmed}, nil
		}
	case map[string]any:
		spec := &AsSpec{}
		known := map[string]struct{}{"mode": {}, "user": {}, "escalate": {}, "method": {}}
		for key := range v {
			if _, ok := known[key]; !ok {
				return nil, fmt.Errorf("unknown field '%s' in 'as' (valid fields: mode, user, escalate, method)", key)
			}
		}

		if mode, ok := v["mode"]; ok {
			s, ok := mode.(string)
			if !ok {
				return nil, fmt.Errorf("'as.mode' must be a string, got %T", mode)
			}
			trimmed := strings.TrimSpace(s)
			switch trimmed {
			case "", AsModeNone, AsModeInherit:
				spec.Mode = trimmed
			default:
				return nil, fmt.Errorf("'as.mode' must be 'none' or 'inherit', got %q", s)
			}
		}

		if user, ok := v["user"]; ok {
			s, ok := user.(string)
			if !ok {
				return nil, fmt.Errorf("'as.user' must be a string, got %T", user)
			}
			trimmed := strings.TrimSpace(s)
			if trimmed != "" && !isTemplateUserExpr(trimmed) && !IsValidTargetUser(trimmed) {
				return nil, fmt.Errorf("invalid target user %q in 'as.user': contains whitespace or unsafe characters", trimmed)
			}
			spec.User = trimmed
		}

		if escalate, ok := v["escalate"]; ok {
			b, ok := escalate.(bool)
			if !ok {
				return nil, fmt.Errorf("'as.escalate' must be a boolean, got %T", escalate)
			}
			spec.Escalate = &b
		}

		if method, ok := v["method"]; ok {
			s, ok := method.(string)
			if !ok {
				return nil, fmt.Errorf("'as.method' must be a string, got %T", method)
			}
			trimmed := strings.TrimSpace(s)
			if trimmed != "" {
				valid := false
				for _, m := range escalationMethods {
					if trimmed == m {
						valid = true
						break
					}
				}
				if !valid {
					return nil, fmt.Errorf("'as.method' must be one of %s, got %q", strings.Join(escalationMethods, ", "), trimmed)
				}
			}
			spec.Method = trimmed
		}

		if spec.Mode == "" && spec.User == "" && spec.Escalate == nil && spec.Method == "" {
			return nil, nil
		}
		return spec, nil
	default:
		return nil, fmt.Errorf("'as' must be a map, a user string (e.g. 'as: deploy'), or 'none'/'inherit'; got %T", raw)
	}
}

// ResolveStepAs merges the step-level `as`, the playbook-level `as`, and the
// CLI escalation defaults. Precedence: step > playbook > CLI. `inherit` at a
// layer defers to the next one; an explicit `none` at a YAML layer is never
// overridden by the CLI flags.
func ResolveStepAs(pb *Playbook, step *Step, cliUser string, cliEscalate bool) (ResolvedAs, error) {
	stepName := "unnamed"
	if step != nil {
		if step.Name != "" {
			stepName = step.Name
		} else if step.Module != "" {
			stepName = step.Module
		}
	}

	stepSpec, err := normalizeAs(step.As)
	if err != nil {
		return ResolvedAs{}, fmt.Errorf("step '%s': %w", stepName, err)
	}
	if stepSpec != nil && stepSpec.Mode == AsModeInherit {
		stepSpec = nil
	}

	var pbSpec *AsSpec
	if pb != nil {
		pbSpec, err = normalizeAs(pb.As)
		if err != nil {
			return ResolvedAs{}, fmt.Errorf("playbook-level 'as': %w", err)
		}
		if pbSpec != nil && pbSpec.Mode == AsModeInherit {
			pbSpec = nil
		}
	}

	spec := stepSpec
	if spec == nil {
		spec = pbSpec
	}
	if spec == nil {
		// CLI layer: the lowest-precedence defaults.
		if cliUser == "" && !cliEscalate {
			return ResolvedAs{}, nil
		}
		return ResolvedAs{User: cliUser, Escalate: cliEscalate}, nil
	}

	if spec.Mode == AsModeNone {
		return ResolvedAs{Forbidden: true}, nil
	}

	if spec.User != "" && !isTemplateUserExpr(spec.User) && !IsValidTargetUser(spec.User) {
		return ResolvedAs{}, fmt.Errorf("invalid target user %q in 'as'", spec.User)
	}
	res := ResolvedAs{User: spec.User, Method: spec.Method}
	if spec.Escalate != nil {
		res.Escalate = *spec.Escalate
		if !*spec.Escalate && spec.User == "" {
			res.Forbidden = true
		}
	}
	return res, nil
}

// validateAs checks an `as` declaration without retaining the parsed form.
func validateAs(raw any) error {
	_, err := normalizeAs(raw)
	return err
}
