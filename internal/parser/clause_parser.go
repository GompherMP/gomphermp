package parser

import (
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"strings"
)

// extractClauses parses every clause in text from left to right until the input
// is exhausted. Whitespace (spaces or tabs) may appear anywhere it is allowed.
//
// The scanner never relies on "first closing parenthesis" shortcuts: clause
// arguments are read with balanced-parenthesis scanning, so nested expressions
// such as schedule(dynamic, len(a)/2) or if(n > 1 && (a || b)) parse correctly.
func extractClauses(text string) ([]Clause, error) {
	var clauses []Clause
	seenSingle := make(map[ClauseKind]bool)

	remaining := strings.TrimSpace(text)
	for remaining != "" {
		name, rest := readWord(remaining)
		if name == "" {
			return nil, fmt.Errorf("expected a clause name, found %q", snippet(remaining))
		}

		parsed, rest2, err := parseClause(name, rest)
		if err != nil {
			return nil, err
		}
		remaining = strings.TrimSpace(rest2)

		for _, clause := range parsed {
			kind := clause.clauseKind()
			if singleOccurrence(kind) {
				if seenSingle[kind] {
					return nil, fmt.Errorf("duplicate clause %q", kind)
				}
				seenSingle[kind] = true
			}
			clauses = append(clauses, clause)
		}
	}

	return clauses, nil
}

// parseClause parses one clause starting at rest (the text after its name).
// It returns the concrete clause(s), the unparsed remainder, and any error.
// Most clauses produce exactly one value; depend may produce several when the
// compact depend(in: a, out: b) form is used.
func parseClause(name, rest string) ([]Clause, string, error) {
	switch name {
	case "private", "firstprivate", "lastprivate", "shared":
		body, remaining, err := readParenBody(name, rest)
		if err != nil {
			return nil, "", err
		}
		vars, err := parseVarList(name, body)
		if err != nil {
			return nil, "", err
		}
		clause, err := makeVarListClause(name, vars)
		if err != nil {
			return nil, "", err
		}
		return []Clause{clause}, remaining, nil

	case "reduction":
		body, remaining, err := readParenBody(name, rest)
		if err != nil {
			return nil, "", err
		}
		clause, err := parseReduction(body)
		if err != nil {
			return nil, "", err
		}
		return []Clause{clause}, remaining, nil

	case "schedule":
		body, remaining, err := readParenBody(name, rest)
		if err != nil {
			return nil, "", err
		}
		clause, err := parseSchedule(body)
		if err != nil {
			return nil, "", err
		}
		return []Clause{clause}, remaining, nil

	case "depend":
		body, remaining, err := readParenBody(name, rest)
		if err != nil {
			return nil, "", err
		}
		clauses, err := parseDepend(body)
		if err != nil {
			return nil, "", err
		}
		return clauses, remaining, nil

	case "grainsize":
		body, remaining, err := readParenBody(name, rest)
		if err != nil {
			return nil, "", err
		}
		raw, expr, err := parseSingleExpr("grainsize", body)
		if err != nil {
			return nil, "", err
		}
		return []Clause{GrainsizeClause{Size: raw, Expr: expr}}, remaining, nil

	case "num_threads":
		body, remaining, err := readParenBody(name, rest)
		if err != nil {
			return nil, "", err
		}
		raw, expr, err := parseSingleExpr("num_threads", body)
		if err != nil {
			return nil, "", err
		}
		return []Clause{NumThreadsClause{Raw: raw, Expr: expr}}, remaining, nil

	case "if":
		body, remaining, err := readParenBody(name, rest)
		if err != nil {
			return nil, "", err
		}
		raw, expr, err := parseSingleExpr("if", body)
		if err != nil {
			return nil, "", err
		}
		return []Clause{IfClause{Raw: raw, Expr: expr}}, remaining, nil

	case "nowait":
		if next := strings.TrimLeft(rest, " \t"); strings.HasPrefix(next, "(") {
			return nil, "", fmt.Errorf("clause %q takes no arguments", name)
		}
		return []Clause{NowaitClause{}}, rest, nil

	case "nogroup":
		if next := strings.TrimLeft(rest, " \t"); strings.HasPrefix(next, "(") {
			return nil, "", fmt.Errorf("clause %q takes no arguments", name)
		}
		return []Clause{NogroupClause{}}, rest, nil
	}

	return nil, "", fmt.Errorf("unknown clause: %q", name)
}

// singleOccurrence reports whether a clause may appear at most once per directive.
func singleOccurrence(kind ClauseKind) bool {
	switch kind {
	case ClauseSchedule, ClauseGrainsize, ClauseNumThreads, ClauseIf, ClauseNowait, ClauseNogroup:
		return true
	}
	return false
}

// makeVarListClause maps a clause name to its concrete variable-list clause type.
func makeVarListClause(kind string, vars []string) (Clause, error) {
	switch kind {
	case "private":
		return PrivateClause{Vars: vars}, nil
	case "firstprivate":
		return FirstPrivateClause{Vars: vars}, nil
	case "lastprivate":
		return LastPrivateClause{Vars: vars}, nil
	case "shared":
		return SharedClause{Vars: vars}, nil
	default:
		return nil, fmt.Errorf("unknown clause: %q", kind)
	}
}

// parseVarList validates a comma-separated list of Go variable names.
// Empty input, empty entries and non-identifier tokens are rejected.
func parseVarList(clause, body string) ([]string, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return nil, fmt.Errorf("clause %q requires at least one variable", clause)
	}

	parts := splitTopLevel(body, ',')
	vars := make([]string, 0, len(parts))
	for _, part := range parts {
		name := strings.TrimSpace(part)
		if name == "" {
			return nil, fmt.Errorf("clause %q has an empty variable name", clause)
		}
		if !isValidVarName(name) {
			return nil, fmt.Errorf("clause %q: %q is not a valid Go variable name", clause, name)
		}
		vars = append(vars, name)
	}
	return vars, nil
}

// isValidVarName reports whether v may name a data-sharing variable.
func isValidVarName(v string) bool {
	return token.IsIdentifier(v) && !token.IsKeyword(v) && v != "_"
}

// reductionOperators is the set of supported reduction operators.
var reductionOperators = map[string]bool{
	"+": true, "-": true, "*": true, "&": true, "|": true, "^": true,
	"&&": true, "||": true, "max": true, "min": true,
}

// parseReduction parses the body of reduction(op:var, ...).
func parseReduction(body string) (Clause, error) {
	idx := topLevelIndex(body, ':')
	if idx < 0 {
		return nil, fmt.Errorf("reduction requires an operator and a variable list, e.g. reduction(+:sum)")
	}

	op := strings.TrimSpace(body[:idx])
	if !reductionOperators[op] {
		return nil, fmt.Errorf("reduction: unsupported operator %q", op)
	}

	vars, err := parseVarList("reduction", body[idx+1:])
	if err != nil {
		return nil, err
	}
	return ReductionClause{Operator: op, Vars: vars}, nil
}

// parseSchedule parses the body of schedule(kind[, chunk]).
func parseSchedule(body string) (Clause, error) {
	parts := splitTopLevel(body, ',')
	kind := strings.TrimSpace(parts[0])
	switch kind {
	case "static", "dynamic", "guided":
	default:
		return nil, fmt.Errorf("schedule: unknown kind %q (want static, dynamic or guided)", kind)
	}

	if len(parts) > 2 {
		return nil, fmt.Errorf("schedule accepts at most a kind and a chunk expression")
	}

	clause := ScheduleClause{Kind: kind}
	if len(parts) == 2 {
		raw := strings.TrimSpace(parts[1])
		if raw == "" {
			return nil, fmt.Errorf("schedule: empty chunk expression")
		}
		expr, err := parseGoExpr(raw)
		if err != nil {
			return nil, fmt.Errorf("schedule: invalid chunk expression %q: %v", raw, err)
		}
		clause.ChunkSize = raw
		clause.ChunkExpr = expr
	}
	return clause, nil
}

// parseDepend parses the body of depend(type: items...). The standard form
// depend(in: x, y) is supported, as is the compact shorthand
// depend(in: a[i], out: b[i+1], inout: s.field), which yields one clause per
// (type, item) group.
func parseDepend(body string) ([]Clause, error) {
	type group struct {
		typ   string
		vars  []string
		exprs []ast.Expr
	}

	segments := splitTopLevel(body, ',')
	var groups []*group

	for _, segment := range segments {
		segment = strings.TrimSpace(segment)
		if segment == "" {
			return nil, fmt.Errorf("depend has an empty item")
		}

		item := segment
		if idx := topLevelIndex(segment, ':'); idx >= 0 {
			typ := strings.TrimSpace(segment[:idx])
			if !isDependType(typ) {
				return nil, fmt.Errorf("depend: unknown dependency type %q (want in, out or inout)", typ)
			}
			item = strings.TrimSpace(segment[idx+1:])
			if item == "" {
				return nil, fmt.Errorf("depend(%s: ) requires at least one item", typ)
			}
			groups = append(groups, &group{typ: typ})
		} else if len(groups) == 0 {
			return nil, fmt.Errorf("depend requires a dependency type, e.g. depend(in: x)")
		}

		expr, err := parseGoExpr(item)
		if err != nil {
			return nil, fmt.Errorf("depend: invalid expression %q: %v", item, err)
		}
		current := groups[len(groups)-1]
		current.vars = append(current.vars, item)
		current.exprs = append(current.exprs, expr)
	}

	clauses := make([]Clause, 0, len(groups))
	for _, g := range groups {
		clauses = append(clauses, DependClause{
			Type:  g.typ,
			Vars:  g.vars,
			Exprs: g.exprs,
		})
	}
	return clauses, nil
}

func isDependType(t string) bool {
	return t == "in" || t == "out" || t == "inout"
}

// parseSingleExpr parses a clause body that must hold exactly one Go expression.
// It returns both the trimmed source text and the parsed expression.
func parseSingleExpr(clause, body string) (string, ast.Expr, error) {
	raw := strings.TrimSpace(body)
	if raw == "" {
		return "", nil, fmt.Errorf("clause %q requires an expression", clause)
	}
	expr, err := parseGoExpr(raw)
	if err != nil {
		return "", nil, fmt.Errorf("clause %q: invalid expression %q: %v", clause, raw, err)
	}
	return raw, expr, nil
}

// parseGoExpr parses a single Go expression, rejecting anything that leaves
// trailing tokens behind.
func parseGoExpr(src string) (ast.Expr, error) {
	expr, err := goparser.ParseExpr(src)
	if err != nil {
		return nil, err
	}
	return expr, nil
}
