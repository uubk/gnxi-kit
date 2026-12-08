package auth

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"google.golang.org/grpc/metadata"
)

// Policy is a gRPC authorization policy as gRFC A43 writes it in JSON: a
// call that matches a deny rule is refused, else one that matches an allow
// rule is let in, and every other call is refused. A rule matches a call
// whose caller's name is one of its principals, whose method is one of its
// paths, and whose metadata holds each of its headers; what a rule leaves
// out matches every call. A principal, path or header value matches
// exactly, as a prefix ending in "*", as a suffix starting with "*", or,
// as "*", any value that is not empty.
type Policy struct {
	Name        string
	deny, allow []rule
}

type rule struct {
	restriction bool
	name        string
	principals  []string
	paths       []string
	headers     []header
}

type header struct {
	key    string
	values []string
}

// policyJSON is the JSON of a Policy.
type policyJSON struct {
	AuditLoggingOptions json.RawMessage `json:"audit_logging_options"`
	Name                string          `json:"name"`
	DenyRules           []ruleJSON      `json:"deny_rules"`
	AllowRules          []ruleJSON      `json:"allow_rules"`
}

type ruleJSON struct {
	Name   string `json:"name"`
	Source *struct {
		Principals []string `json:"principals"`
	} `json:"source"`
	Request *struct {
		Paths   []string `json:"paths"`
		Headers []struct {
			Key    string   `json:"key"`
			Values []string `json:"values"`
		} `json:"headers"`
	} `json:"request"`
}

// ParsePolicy reads the JSON of a policy. A member it does not know is an
// error, so that no rule is read for less than it says.
func ParsePolicy(text string) (*Policy, error) {
	return parsePolicy(text, false)
}

// ParseRestriction reads a policy layered on top of roles. Such a policy
// requires explicit allows and lower-case header names; a missing header
// or principal matches no predicate. Accounting runs independently.
func ParseRestriction(text string) (*Policy, error) {
	return parsePolicy(text, true)
}

func parsePolicy(text string, restriction bool) (*Policy, error) {
	var j policyJSON
	dec := json.NewDecoder(bytes.NewReader([]byte(text)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&j); err != nil {
		return nil, fmt.Errorf("the policy: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("the policy: more than one JSON value")
	}
	if !restriction && j.AuditLoggingOptions != nil {
		return nil, errors.New("audit_logging_options is not supported")
	}
	if restriction && len(j.AllowRules) == 0 {
		return nil, errors.New("the policy has no allow_rules")
	}
	if j.Name == "" {
		return nil, errors.New("the policy has no name")
	}
	p := &Policy{Name: j.Name}
	var err error
	if p.deny, err = rules(j.DenyRules, "deny", restriction); err != nil {
		return nil, err
	}
	if p.allow, err = rules(j.AllowRules, "allow", restriction); err != nil {
		return nil, err
	}
	return p, nil
}

func rules(js []ruleJSON, kind string, restriction bool) ([]rule, error) {
	seen := map[string]bool{}
	var out []rule
	for _, j := range js {
		switch {
		case j.Name == "":
			return nil, fmt.Errorf("a %s rule has no name", kind)
		case seen[j.Name] && !restriction:
			return nil, fmt.Errorf("two %s rules are named %q", kind, j.Name)
		}
		seen[j.Name] = true
		r := rule{name: j.Name, restriction: restriction}
		if j.Source != nil {
			r.principals = j.Source.Principals
		}
		if j.Request != nil {
			r.paths = j.Request.Paths
			for _, h := range j.Request.Headers {
				key := strings.ToLower(h.Key)
				if restriction && (key != h.Key || len(h.Values) == 0) {
					return nil, fmt.Errorf("rule %q: a header needs a lower-case key and values", j.Name)
				}
				if err := checkHeader(key, restriction); err != nil {
					return nil, fmt.Errorf("the %s rule %q: %w", kind, j.Name, err)
				}
				r.headers = append(r.headers, header{key: key, values: h.Values})
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// hopByHop are the headers gRFC A43 does not match on, besides pseudo
// headers and those of gRPC.
var hopByHop = map[string]bool{
	"host": true, "connection": true, "keep-alive": true, "proxy-authenticate": true, "proxy-authorization": true,
	"te": true, "trailer": true, "transfer-encoding": true, "upgrade": true,
}

func checkHeader(key string, restriction bool) error {
	switch {
	case key == "":
		return errors.New("a header has no key")
	case strings.HasPrefix(key, ":"), strings.HasPrefix(key, "grpc-"), key == "host", !restriction && hopByHop[key]:
		return fmt.Errorf("the header %q cannot be matched", key)
	}
	return nil
}

// Decide tells whether the policy lets the caller of the name call the
// method with the metadata, and the rule that decided; none when no rule
// matched.
func (p *Policy) Decide(principal, method string, md metadata.MD) (allow bool, by string) {
	for _, r := range p.deny {
		if r.matches(principal, method, md) {
			return false, r.name
		}
	}
	for _, r := range p.allow {
		if r.matches(principal, method, md) {
			return true, r.name
		}
	}
	return false, ""
}

func (r rule) matches(principal, method string, md metadata.MD) bool {
	if len(r.principals) > 0 && (r.restriction && principal == "" || !r.anyMatch(r.principals, principal)) {
		return false
	}
	if len(r.paths) > 0 && !r.anyMatch(r.paths, method) {
		return false
	}
	for _, h := range r.headers {
		values := md.Get(h.key)
		if r.restriction && len(values) == 0 || !r.anyMatch(h.values, strings.Join(values, ",")) {
			return false
		}
	}
	return true
}

func anyMatch(patterns []string, value string) bool {
	for _, p := range patterns {
		if match(p, value) {
			return true
		}
	}
	return false
}

func (r rule) anyMatch(patterns []string, value string) bool {
	if !r.restriction {
		return anyMatch(patterns, value)
	}
	return slices.ContainsFunc(patterns, func(p string) bool {
		if suffix, ok := strings.CutPrefix(p, "*"); ok {
			return strings.HasSuffix(value, suffix)
		}
		return match(p, value)
	})
}

func match(pattern, value string) bool {
	switch {
	case pattern == "*":
		return value != ""
	case strings.HasSuffix(pattern, "*"):
		return strings.HasPrefix(value, strings.TrimSuffix(pattern, "*"))
	case strings.HasPrefix(pattern, "*"):
		return strings.HasSuffix(value, strings.TrimPrefix(pattern, "*"))
	}
	return pattern == value
}
