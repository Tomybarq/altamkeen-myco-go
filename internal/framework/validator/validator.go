// Package validator implements Laravel-style rule-string validation
// ("required|string|max:255") with localized (en/ar) messages and a 422 field
// bag compatible with the HTTP error envelope.
package validator

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/altamkeen/myco/internal/framework/apperr"
)

// Checker evaluates row-existence queries for the exists and unique rules.
// query is a plain "SELECT 1 FROM ..." statement; Exists reports whether it
// returns at least one row. It is satisfied by orm.ExistsQuerier, keeping the
// validator independent from the ORM package.
type Checker interface {
	Exists(ctx context.Context, query string, args ...any) (bool, error)
}

// Option configures a Validator.
type Option func(*Validator)

// WithChecker enables the exists and unique rules.
func WithChecker(c Checker) Option {
	return func(v *Validator) { v.checker = c }
}

// WithLocale selects the message catalogue ("en" default, "ar" supported).
// Unknown locales fall back to "en".
func WithLocale(locale string) Option {
	return func(v *Validator) {
		if _, ok := catalog[locale]; ok {
			v.locale = locale
		}
	}
}

// WithMessages overrides messages per "field.rule" (for example
// "email.required": "We need your email address.").
func WithMessages(msgs map[string]string) Option {
	return func(v *Validator) {
		if v.custom == nil {
			v.custom = make(map[string]string, len(msgs))
		}
		for k, m := range msgs {
			v.custom[k] = m
		}
	}
}

// Validator validates attribute bags against rule strings.
type Validator struct {
	checker Checker
	locale  string
	custom  map[string]string
}

// New builds a Validator.
func New(opts ...Option) *Validator {
	v := &Validator{locale: "en"}
	for _, opt := range opts {
		opt(v)
	}
	return v
}

// Validate returns the per-field error bag, or nil when every rule passes.
func (v *Validator) Validate(ctx context.Context, data map[string]any, rules map[string]string) map[string][]string {
	var bag map[string][]string
	for field, ruleStr := range rules {
		value, present := data[field]
		for _, raw := range splitRules(ruleStr) {
			name, param, _ := strings.Cut(raw, ":")
			if !ruleCheck(name, value, present, param, field, v.checker, ctx) {
				if bag == nil {
					bag = make(map[string][]string)
				}
				bag[field] = append(bag[field], v.message(field, name, param))
				break // one message per field keeps the bag readable
			}
		}
	}
	return bag
}

// Err validates and converts failures into a typed validation error (HTTP 422).
// Returns nil when validation passes.
func (v *Validator) Err(ctx context.Context, data map[string]any, rules map[string]string) error {
	if bag := v.Validate(ctx, data, rules); len(bag) > 0 {
		return apperr.Validation(bag)
	}
	return nil
}

// splitRules splits a rule string on "|" while ignoring empty segments.
func splitRules(s string) []string {
	parts := strings.Split(s, "|")
	out := parts[:0]
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

var (
	identifierRe = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)
	uuidRe       = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	emailRe      = regexp.MustCompile(`^[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}$`)
)

// isEmpty treats nil, empty string and zero-length slices as empty.
func isEmpty(value any, present bool) bool {
	if !present || value == nil {
		return true
	}
	switch x := value.(type) {
	case string:
		return strings.TrimSpace(x) == ""
	case []string:
		return len(x) == 0
	case []any:
		return len(x) == 0
	case *string:
		return x == nil || strings.TrimSpace(*x) == ""
	case *time.Time:
		return x == nil
	}
	return false
}

// ruleCheck evaluates a single rule. present reports whether the key was in
// the data bag (distinguishing "missing" from "explicitly empty").
func ruleCheck(name string, value any, present bool, param, field string, checker Checker, ctx context.Context) bool {
	// Implicit rules that run even when the value is absent.
	switch name {
	case "required":
		return !isEmpty(value, present)
	case "nullable":
		return true
	}
	// All other rules are skipped when the value is absent or empty, unless
	// the value is a non-empty string/number.
	if isEmpty(value, present) {
		return true
	}

	switch name {
	case "string":
		_, ok := value.(string)
		return ok
	case "integer":
		switch x := value.(type) {
		case int, int32, int64, uint, uint32, uint64:
			return true
		case float64:
			return x == float64(int64(x))
		case string:
			_, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
			return err == nil
		}
		return false
	case "numeric":
		switch x := value.(type) {
		case int, int32, int64, uint, uint32, uint64, float32, float64:
			return true
		case string:
			_, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
			return err == nil
		}
		return false
	case "boolean":
		switch x := value.(type) {
		case bool:
			return true
		case string:
			switch strings.ToLower(strings.TrimSpace(x)) {
			case "1", "0", "true", "false":
				return true
			}
		case int:
			return x == 0 || x == 1
		}
		return false
	case "email":
		s, ok := value.(string)
		return ok && len(s) <= 254 && emailRe.MatchString(strings.TrimSpace(s))
	case "uuid":
		s, ok := value.(string)
		return ok && uuidRe.MatchString(strings.TrimSpace(s))
	case "date":
		_, ok := value.(time.Time)
		if ok {
			return true
		}
		if s, ok := value.(string); ok {
			for _, layout := range []string{time.RFC3339, "2006-01-02", "2006-01-02 15:04:05"} {
				if _, err := time.Parse(layout, strings.TrimSpace(s)); err == nil {
					return true
				}
			}
		}
		return false
	case "min":
		n, err := strconv.ParseFloat(param, 64)
		if err != nil {
			return true
		}
		return measure(value) >= n
	case "max":
		n, err := strconv.ParseFloat(param, 64)
		if err != nil {
			return true
		}
		return measure(value) <= n
	case "in":
		s, ok := value.(string)
		if !ok {
			s = fmt.Sprint(value)
		}
		for _, allowed := range strings.Split(param, ",") {
			if s == strings.TrimSpace(allowed) {
				return true
			}
		}
		return false
	case "exists", "unique":
		return dbCheck(ctx, checker, name, param, value)
	}
	// Unknown rule names are ignored so forward-compatible rule strings do not
	// break callers; unknown typos fail visible tests instead.
	return true
}

// measure returns the comparable size of a value: rune length for strings,
// numeric magnitude for numbers, element count for slices.
func measure(value any) float64 {
	switch x := value.(type) {
	case string:
		return float64(len([]rune(strings.TrimSpace(x))))
	case []string:
		return float64(len(x))
	case []any:
		return float64(len(x))
	case int:
		return float64(x)
	case int32:
		return float64(x)
	case int64:
		return float64(x)
	case uint:
		return float64(x)
	case uint32:
		return float64(x)
	case uint64:
		return float64(x)
	case float32:
		return float64(x)
	case float64:
		return x
	}
	return 0
}

// dbCheck implements exists:table,col and unique:table,col. Identifiers are
// whitelisted with a strict snake_case regex; values travel as bind params.
func dbCheck(ctx context.Context, checker Checker, rule, param string, value any) bool {
	table, col, ok := strings.Cut(param, ",")
	if !ok || !identifierRe.MatchString(table) || !identifierRe.MatchString(col) {
		return false
	}
	if checker == nil {
		// Without a checker the rule cannot be evaluated; fail closed so a
		// missing wiring never silently skips a uniqueness guarantee.
		return false
	}
	// The Checker contract is "does this SELECT return any row?" — orm's
	// ExistsQuerier wraps the statement in SELECT EXISTS(...) itself.
	query := fmt.Sprintf("SELECT 1 FROM %s WHERE %s = $1", table, col)
	found, err := checker.Exists(ctx, query, value)
	if err != nil {
		// A database error must not masquerade as "valid".
		return false
	}
	if rule == "exists" {
		return found
	}
	return !found
}

// message renders the localized failure message for field/rule.
func (v *Validator) message(field, rule, param string) string {
	attr := strings.ReplaceAll(field, "_", " ")
	if v.custom != nil {
		if m, ok := v.custom[field+"."+rule]; ok {
			return m
		}
	}
	msgs, ok := catalog[v.locale]
	if !ok {
		msgs = catalog["en"]
	}
	tmpl, ok := msgs[rule]
	if !ok {
		tmpl = catalog["en"][rule]
	}
	if tmpl == "" {
		tmpl = "The :attribute field is invalid."
	}
	r := strings.NewReplacer(":attribute", attr, ":min", param, ":max", param, ":value", param)
	return r.Replace(tmpl)
}

// AsValidation extracts the field bag from an apperr validation error.
func AsValidation(err error) (map[string][]string, bool) {
	var e *apperr.Error
	if errors.As(err, &e) && e.Kind == apperr.KindValidation {
		return e.Fields, true
	}
	return nil, false
}
