package parser

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strings"
)

// AnnotatedNode pairs a parsed GompherMP directive with its corresponding Go syntax node.
type AnnotatedNode struct {
	Directive Directive // concrete type: ParallelDirective, ForDirective, etc.
}

// ParseResult holds the complete context of a parsed Go file,
// including the spatial data (FileSet) and the extracted GompherMP nodes.
type ParseResult struct {
	FileSet *token.FileSet
	File    *ast.File
	Nodes   []AnnotatedNode
}

// Parse is a convenience wrapper around ParseFile that allocates its own
// FileSet. The filename is only used for error messages.
func Parse(filename string, src any) (*ParseResult, error) {
	return ParseFile(token.NewFileSet(), filename, src)
}

// ParseFile parses src using the caller-supplied FileSet. Sharing a single
// FileSet across the files of one package keeps every token.Pos comparable,
// which multi-file package compilation relies on.
//
// It reads raw Go source code, builds the native Abstract Syntax Tree,
// and extracts all valid //gompher directives anchored to their executable blocks.
func ParseFile(fset *token.FileSet, filename string, src any) (*ParseResult, error) {
	if fset == nil {
		return nil, fmt.Errorf("parser: nil FileSet")
	}

	file, err := parser.ParseFile(fset, filename, src, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("Go syntax error: %w", err)
	}

	nodes, err := extractAnnotatedNodes(fset, file)
	if err != nil {
		return nil, err
	}

	return &ParseResult{
		FileSet: fset,
		File:    file,
		Nodes:   nodes,
	}, nil
}

// targetEntry records one candidate statement a directive may annotate.
type targetEntry struct {
	stmt ast.Stmt
	line int
}

// containerEntry records one statement-list container (block or switch clause)
// in which a point directive may live.
type containerEntry struct {
	node     ast.Node
	open     token.Pos
	close    token.Pos
	inFunc   bool
	children []span
}

// span is a half-open source region occupied by a direct child of a container.
type span struct {
	open  token.Pos
	close token.Pos
}

// extractAnnotatedNodes maps //gompher directives to their corresponding Go AST nodes.
// It scans the file's comment groups in source order, attaches each directive to
// the statement that textually follows it, and validates the whole file.
func extractAnnotatedNodes(fset *token.FileSet, file *ast.File) ([]AnnotatedNode, error) {
	targets := collectTargets(fset, file)
	funcRanges := collectFuncRanges(file)
	containers := collectContainers(file, funcRanges)

	var result []AnnotatedNode

	for _, group := range file.Comments {
		directives := directiveComments(group)
		if len(directives) == 0 {
			continue
		}
		if len(directives) > 1 {
			return nil, fmt.Errorf("%s: multiple //gompher directives annotate the same statement", formatPos(fset, directives[0].Pos()))
		}

		comment := directives[0]
		directive, err := parseGompherComment(fset, comment)
		if err != nil {
			return nil, err
		}

		kind := directive.directiveKind()
		if isPointDirective(kind) {
			container, err := findContainer(containers, fset, comment)
			if err != nil {
				return nil, err
			}
			directive = setContainer(directive, container)
		} else {
			endLine := fset.Position(group.End()).Line
			target, err := nextTarget(fset, targets, file.Comments, comment, endLine)
			if err != nil {
				return nil, err
			}
			directive, err = setTarget(fset, directive, target)
			if err != nil {
				return nil, err
			}
		}

		result = append(result, AnnotatedNode{Directive: directive})
	}

	if err := validateSectionContext(fset, result); err != nil {
		return nil, err
	}

	// Preserve source file ordering to ensure the transformer processes the AST chronologically.
	sort.Slice(result, func(i, j int) bool {
		return getDirectiveLine(result[i].Directive) < getDirectiveLine(result[j].Directive)
	})

	return result, nil
}

// directiveComments returns the //gompher comments inside a group, if any.
func directiveComments(group *ast.CommentGroup) []*ast.Comment {
	var out []*ast.Comment
	for _, c := range group.List {
		if isGompherComment(c.Text) {
			out = append(out, c)
		}
	}
	return out
}

// collectTargets gathers every statement in the file, sorted by position.
func collectTargets(fset *token.FileSet, file *ast.File) []targetEntry {
	var targets []targetEntry
	ast.Inspect(file, func(n ast.Node) bool {
		stmt, ok := n.(ast.Stmt)
		if !ok {
			return true
		}
		targets = append(targets, targetEntry{
			stmt: stmt,
			line: fset.Position(stmt.Pos()).Line,
		})
		return true
	})
	sort.Slice(targets, func(i, j int) bool {
		return targets[i].stmt.Pos() < targets[j].stmt.Pos()
	})
	return targets
}

// collectFuncRanges records the brace span of every function body (declarations
// and literals) so point directives can be checked for function context.
func collectFuncRanges(file *ast.File) []containerEntry {
	var ranges []containerEntry
	ast.Inspect(file, func(n ast.Node) bool {
		switch fn := n.(type) {
		case *ast.FuncDecl:
			if fn.Body != nil {
				ranges = append(ranges, containerEntry{open: fn.Body.Lbrace, close: fn.Body.Rbrace})
			}
		case *ast.FuncLit:
			if fn.Body != nil {
				ranges = append(ranges, containerEntry{open: fn.Body.Lbrace, close: fn.Body.Rbrace})
			}
		}
		return true
	})
	return ranges
}

// collectContainers gathers every statement-list container: block statements and
// the individual clauses of switch/type-switch/select statements.
func collectContainers(file *ast.File, funcRanges []containerEntry) []containerEntry {
	var containers []containerEntry

	add := func(node ast.Node, open, close token.Pos, children []ast.Stmt) {
		entry := containerEntry{
			node:   node,
			open:   open,
			close:  close,
			inFunc: withinAny(open, funcRanges),
		}
		for _, child := range children {
			entry.children = append(entry.children, span{open: child.Pos(), close: child.End()})
		}
		containers = append(containers, entry)
	}

	addClauses := func(body *ast.BlockStmt) {
		if body == nil {
			return
		}
		for _, stmt := range body.List {
			switch cl := stmt.(type) {
			case *ast.CaseClause:
				add(cl, cl.Colon, body.Rbrace, cl.Body)
			case *ast.CommClause:
				add(cl, cl.Colon, body.Rbrace, cl.Body)
			}
		}
	}

	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.BlockStmt:
			add(node, node.Lbrace, node.Rbrace, node.List)
		case *ast.SwitchStmt:
			addClauses(node.Body)
		case *ast.TypeSwitchStmt:
			addClauses(node.Body)
		case *ast.SelectStmt:
			addClauses(node.Body)
		}
		return true
	})
	return containers
}

// withinAny reports whether p falls inside one of the recorded ranges.
func withinAny(p token.Pos, ranges []containerEntry) bool {
	for _, r := range ranges {
		if p >= r.open && p <= r.close {
			return true
		}
	}
	return false
}

// findContainer returns the innermost statement-list container in which the
// directive comment sits directly, validating that it is inside a function body.
// A comment inside a struct literal or a nested expression is not a direct
// member of the surrounding block, so such placement is rejected.
func findContainer(containers []containerEntry, fset *token.FileSet, c *ast.Comment) (ast.Node, error) {
	where := formatPos(fset, c.Pos())

	var best *containerEntry
	for i := range containers {
		ce := &containers[i]
		if !(ce.open < c.Pos() && c.Pos() < ce.close) {
			continue
		}
		// The comment must not be inside one of this container's direct children.
		if withinSpans(c.Pos(), ce.children) {
			continue
		}
		if best == nil || ce.open > best.open {
			best = ce
		}
	}

	if best == nil {
		return nil, fmt.Errorf("%s: directive must appear inside a function body", where)
	}
	if !best.inFunc {
		return nil, fmt.Errorf("%s: directive must appear inside a function body", where)
	}
	return best.node, nil
}

// withinSpans reports whether p falls inside any of the given spans.
func withinSpans(p token.Pos, spans []span) bool {
	for _, s := range spans {
		if p >= s.open && p <= s.close {
			return true
		}
	}
	return false
}

// nextTarget returns the statement a node-directive annotates and enforces
// adjacency. Plain comment lines between the directive and its target are
// skipped (they are explanatory, never separators); a blank line detaches the
// directive and is rejected with a clear error.
func nextTarget(fset *token.FileSet, targets []targetEntry, groups []*ast.CommentGroup, directive *ast.Comment, endLine int) (ast.Stmt, error) {
	where := formatPos(fset, directive.Pos())
	name := directiveName(directive)

	allowed := endLine
	for _, group := range groups {
		startLine := fset.Position(group.Pos()).Line
		if startLine <= allowed {
			continue
		}
		if startLine != allowed+1 {
			break // a blank line separates the directive from what follows
		}
		// The group directly follows the allowed line; only plain comments may
		// be bridged. Another //gompher line here is a different directive.
		hasDirective := false
		for _, c := range group.List {
			if isGompherComment(c.Text) {
				hasDirective = true
				break
			}
		}
		if hasDirective {
			break
		}
		allowed = fset.Position(group.End()).Line
	}

	idx := sort.Search(len(targets), func(i int) bool {
		return targets[i].line > allowed
	})
	if idx >= len(targets) {
		return nil, fmt.Errorf("%s: directive %q has no target statement", where, name)
	}

	target := targets[idx]
	if target.line != allowed+1 {
		return nil, fmt.Errorf("%s: directive %q must be immediately before its target statement (commented line %d, target line %d)", where, name, allowed, target.line)
	}
	return target.stmt, nil
}

// directiveName renders the directive text for error messages, stopping at the
// first parenthesis so clauses are not repeated.
func directiveName(c *ast.Comment) string {
	text := strings.TrimSpace(strings.TrimPrefix(c.Text, "//gompher"))
	if idx := strings.IndexAny(text, " \t("); idx >= 0 {
		text = text[:idx]
	}
	return text
}

// setTarget attaches the target statement to a node-requiring directive, after
// validating that the Go node kind matches the directive.
func setTarget(fset *token.FileSet, dir Directive, target ast.Stmt) (Directive, error) {
	kind := dir.directiveKind()
	where := formatPos(fset, dirPos(dir))

	switch kind {
	case DirFor, DirParallelFor, DirTaskloop:
		switch target.(type) {
		case *ast.ForStmt, *ast.RangeStmt:
			// valid
		default:
			return nil, fmt.Errorf("%s: directive %q requires a for or range loop, got %T", where, kind, target)
		}
	case DirAtomic:
		switch target.(type) {
		case *ast.AssignStmt, *ast.IncDecStmt:
			// valid
		default:
			return nil, fmt.Errorf("%s: directive %q requires an assignment or increment/decrement statement, got %T", where, kind, target)
		}
	case DirParallel, DirSections, DirParallelSections, DirSection, DirSingle, DirMaster, DirCritical, DirTask, DirTaskgroup:
		if _, ok := target.(*ast.BlockStmt); !ok {
			return nil, fmt.Errorf("%s: directive %q requires a block statement, got %T", where, kind, target)
		}
	}

	return attachTarget(dir, target), nil
}

// attachTarget injects the target into the concrete directive struct.
func attachTarget(dir Directive, target ast.Stmt) Directive {
	switch d := dir.(type) {
	case ForDirective:
		d.Target = target
		return d
	case ParallelForDirective:
		d.Target = target
		return d
	case TaskloopDirective:
		d.Target = target
		return d
	case ParallelDirective:
		d.Node = target
		return d
	case ParallelSectionsDirective:
		d.Node = target
		return d
	case SectionsDirective:
		d.Node = target
		return d
	case SectionDirective:
		d.Node = target
		return d
	case SingleDirective:
		d.Node = target
		return d
	case MasterDirective:
		d.Node = target
		return d
	case CriticalDirective:
		d.Node = target
		return d
	case AtomicDirective:
		d.Node = target
		return d
	case TaskDirective:
		d.Node = target
		return d
	case TaskgroupDirective:
		d.Node = target
		return d
	default:
		return dir
	}
}

// setContainer injects the enclosing statement-list container into a point directive.
func setContainer(dir Directive, container ast.Node) Directive {
	switch d := dir.(type) {
	case BarrierDirective:
		d.Container = container
		return d
	case TaskwaitDirective:
		d.Container = container
		return d
	default:
		return dir
	}
}

// isPointDirective reports whether a directive is a standalone synchronization
// point with no target statement.
func isPointDirective(kind DirectiveKind) bool {
	return kind == DirBarrier || kind == DirTaskwait
}

// dirPos returns the source position recorded on a directive.
func dirPos(dir Directive) token.Pos {
	switch d := dir.(type) {
	case ParallelDirective:
		return d.Pos
	case ForDirective:
		return d.Pos
	case ParallelForDirective:
		return d.Pos
	case SectionsDirective:
		return d.Pos
	case ParallelSectionsDirective:
		return d.Pos
	case SectionDirective:
		return d.Pos
	case SingleDirective:
		return d.Pos
	case MasterDirective:
		return d.Pos
	case CriticalDirective:
		return d.Pos
	case BarrierDirective:
		return d.Pos
	case AtomicDirective:
		return d.Pos
	case TaskDirective:
		return d.Pos
	case TaskwaitDirective:
		return d.Pos
	case TaskgroupDirective:
		return d.Pos
	case TaskloopDirective:
		return d.Pos
	default:
		return token.NoPos
	}
}

// getDirectiveLine extracts the source line number from any directive.
// Used primarily to preserve the top-to-bottom execution order.
func getDirectiveLine(dir Directive) int {
	return dir.line()
}

// validateSectionContext enforces the sections/section hierarchy:
//
//   - every //gompher section must be a direct child statement of a
//     //gompher sections or //gompher parallel sections block;
//   - every direct child statement of a sections block must itself be a section.
func validateSectionContext(fset *token.FileSet, result []AnnotatedNode) error {
	sectionsBlocks := make(map[*ast.BlockStmt]bool)
	sectionsOf := make(map[*ast.BlockStmt]SectionDirective)

	for _, n := range result {
		switch d := n.Directive.(type) {
		case SectionsDirective:
			if block, ok := d.Node.(*ast.BlockStmt); ok {
				sectionsBlocks[block] = true
			}
		case ParallelSectionsDirective:
			if block, ok := d.Node.(*ast.BlockStmt); ok {
				sectionsBlocks[block] = true
			}
		case SectionDirective:
			if block, ok := d.Node.(*ast.BlockStmt); ok {
				sectionsOf[block] = d
			}
		}
	}

	// Each section must be a direct child of exactly one sections block.
	for block, section := range sectionsOf {
		if !directChildOfAny(block, sectionsBlocks) {
			return fmt.Errorf("%s: directive %q must be a direct child statement of a //gompher sections block", formatPos(fset, section.Pos), DirSection)
		}
	}

	// Every direct child statement of a sections block must be a section.
	for block := range sectionsBlocks {
		for _, stmt := range block.List {
			child, ok := stmt.(*ast.BlockStmt)
			if !ok {
				return fmt.Errorf("%s: non-section statement directly inside a //gompher sections block (got %T)", formatPos(fset, stmt.Pos()), stmt)
			}
			if _, ok := sectionsOf[child]; !ok {
				return fmt.Errorf("%s: non-section statement directly inside a //gompher sections block (missing //gompher section)", formatPos(fset, stmt.Pos()))
			}
		}
	}

	return nil
}

// directChildOfAny reports whether block is an element of one of the given blocks' statement lists.
func directChildOfAny(block *ast.BlockStmt, parents map[*ast.BlockStmt]bool) bool {
	for parent := range parents {
		for _, stmt := range parent.List {
			if stmt == block {
				return true
			}
		}
	}
	return false
}

// isGompherComment reports whether a raw comment starts with the //gompher
// marker followed by whitespace or end-of-line.
func isGompherComment(text string) bool {
	rest, ok := strings.CutPrefix(text, "//gompher")
	if !ok {
		return false
	}
	return rest == "" || rest[0] == ' ' || rest[0] == '\t'
}

// parseGompherComment isolates spatial tracking from the lexical parsing of a directive.
func parseGompherComment(fset *token.FileSet, c *ast.Comment) (Directive, error) {
	line := fset.Position(c.Pos()).Line
	text := strings.TrimSpace(strings.TrimPrefix(c.Text, "//gompher"))

	directive, err := parseDirectiveText(text, c.Pos(), line)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", formatPos(fset, c.Pos()), err)
	}
	return directive, nil
}

// parseDirectiveText translates a raw comment string into a strongly-typed Directive struct.
// It acts as the orchestrator: identifying the kind, then delegating construction.
func parseDirectiveText(text string, p token.Pos, line int) (Directive, error) {
	if text == "" {
		return nil, fmt.Errorf("empty //gompher directive")
	}

	kind, rest, err := extractKind(text)
	if err != nil {
		return nil, err
	}

	return buildDirective(kind, rest, pos{Pos: p, Line: line})
}

// buildDirective constructs the concrete Directive for an already-validated kind.
// Separated from parseDirectiveText so the terminal error return is reachable from tests.
func buildDirective(kind DirectiveKind, rest string, srcPos pos) (Directive, error) {
	switch kind {
	case DirParallel:
		return clauseDirective(kind, rest, srcPos, func(clauses []Clause) Directive {
			return ParallelDirective{Clauses: clauses, pos: srcPos}
		})
	case DirFor:
		return clauseDirective(kind, rest, srcPos, func(clauses []Clause) Directive {
			return ForDirective{Clauses: clauses, pos: srcPos}
		})
	case DirParallelFor:
		return clauseDirective(kind, rest, srcPos, func(clauses []Clause) Directive {
			return ParallelForDirective{Clauses: clauses, pos: srcPos}
		})
	case DirSections:
		return clauseDirective(kind, rest, srcPos, func(clauses []Clause) Directive {
			return SectionsDirective{Clauses: clauses, pos: srcPos}
		})
	case DirParallelSections:
		return clauseDirective(kind, rest, srcPos, func(clauses []Clause) Directive {
			return ParallelSectionsDirective{Clauses: clauses, pos: srcPos}
		})
	case DirSingle:
		return clauseDirective(kind, rest, srcPos, func(clauses []Clause) Directive {
			return SingleDirective{Clauses: clauses, pos: srcPos}
		})
	case DirTask:
		return clauseDirective(kind, rest, srcPos, func(clauses []Clause) Directive {
			return TaskDirective{Clauses: clauses, pos: srcPos}
		})
	case DirTaskloop:
		return clauseDirective(kind, rest, srcPos, func(clauses []Clause) Directive {
			return TaskloopDirective{Clauses: clauses, pos: srcPos}
		})

	case DirSection:
		if err := requireNoRest(kind, rest); err != nil {
			return nil, err
		}
		return SectionDirective{pos: srcPos}, nil

	case DirMaster:
		if err := requireNoRest(kind, rest); err != nil {
			return nil, err
		}
		return MasterDirective{pos: srcPos}, nil

	case DirBarrier:
		if err := requireNoRest(kind, rest); err != nil {
			return nil, err
		}
		return BarrierDirective{pos: srcPos}, nil

	case DirTaskwait:
		if err := requireNoRest(kind, rest); err != nil {
			return nil, err
		}
		return TaskwaitDirective{pos: srcPos}, nil

	case DirTaskgroup:
		if err := requireNoRest(kind, rest); err != nil {
			return nil, err
		}
		return TaskgroupDirective{pos: srcPos}, nil

	case DirCritical:
		name, err := parseCriticalName(rest)
		if err != nil {
			return nil, err
		}
		return CriticalDirective{Name: name, pos: srcPos}, nil

	case DirAtomic:
		mode, err := parseAtomicMode(rest)
		if err != nil {
			return nil, err
		}
		return AtomicDirective{Mode: mode, pos: srcPos}, nil
	}

	return nil, fmt.Errorf("unknown directive: %q", kind)
}

// clauseDirective parses and validates clauses, then builds the concrete directive.
func clauseDirective(kind DirectiveKind, rest string, srcPos pos, build func([]Clause) Directive) (Directive, error) {
	clauses, err := extractClauses(rest)
	if err != nil {
		return nil, err
	}
	if err := validateClauses(kind, clauses); err != nil {
		return nil, err
	}
	return build(clauses), nil
}

// requireNoRest rejects trailing text on directives that accept no clauses.
func requireNoRest(kind DirectiveKind, rest string) error {
	if strings.TrimSpace(rest) != "" {
		return fmt.Errorf("directive %q accepts no clauses, found %q", kind, snippet(rest))
	}
	return nil
}

// parseCriticalName parses the optional "(name)" suffix of critical.
func parseCriticalName(rest string) (string, error) {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return "", nil
	}
	if !strings.HasPrefix(rest, "(") {
		return "", fmt.Errorf("critical name must use parentheses: critical(name)")
	}
	end, ok := matchingParen(rest, 0)
	if !ok {
		return "", fmt.Errorf("critical has unbalanced parentheses")
	}
	if strings.TrimSpace(rest[end+1:]) != "" {
		return "", fmt.Errorf("critical has trailing text after its name: %q", snippet(rest[end+1:]))
	}
	name := strings.TrimSpace(rest[1:end])
	if name == "" {
		return "", fmt.Errorf("critical name cannot be empty")
	}
	if !isValidVarName(name) {
		return "", fmt.Errorf("critical: %q is not a valid lock name", name)
	}
	return name, nil
}

// parseAtomicMode parses the optional read/write/update kind of atomic.
func parseAtomicMode(rest string) (string, error) {
	word, extra := readWord(rest)
	if word == "" {
		if strings.TrimSpace(extra) != "" {
			return "", fmt.Errorf("invalid atomic mode: %q", snippet(rest))
		}
		return "", nil
	}
	if strings.TrimSpace(extra) != "" {
		return "", fmt.Errorf("invalid atomic mode: %q", snippet(rest))
	}
	switch word {
	case "read", "write", "update":
		return word, nil
	}
	return "", fmt.Errorf("invalid atomic mode: %q (want read, write or update)", word)
}

// extractKind identifies the base directive name and returns the remaining text.
// Composite names ("parallel for", "parallel sections") are resolved by reading
// the next word, so tabs and repeated spaces are accepted as separators.
func extractKind(text string) (DirectiveKind, string, error) {
	if strings.TrimSpace(text) == "" {
		return "", "", fmt.Errorf("empty //gompher directive")
	}

	word, rest := readWord(text)

	switch word {
	case "parallel":
		next, rest2 := readWord(rest)
		switch next {
		case "for":
			return DirParallelFor, strings.TrimSpace(rest2), nil
		case "sections":
			return DirParallelSections, strings.TrimSpace(rest2), nil
		}
		return DirParallel, strings.TrimSpace(rest), nil

	case "for":
		return DirFor, strings.TrimSpace(rest), nil
	case "sections":
		return DirSections, strings.TrimSpace(rest), nil
	case "section":
		return DirSection, strings.TrimSpace(rest), nil
	case "single":
		return DirSingle, strings.TrimSpace(rest), nil
	case "master":
		return DirMaster, strings.TrimSpace(rest), nil
	case "critical":
		return DirCritical, strings.TrimSpace(rest), nil
	case "barrier":
		return DirBarrier, strings.TrimSpace(rest), nil
	case "atomic":
		return DirAtomic, strings.TrimSpace(rest), nil
	case "task":
		return DirTask, strings.TrimSpace(rest), nil
	case "taskwait":
		return DirTaskwait, strings.TrimSpace(rest), nil
	case "taskgroup":
		return DirTaskgroup, strings.TrimSpace(rest), nil
	case "taskloop":
		return DirTaskloop, strings.TrimSpace(rest), nil
	}

	if word == "" {
		return "", "", fmt.Errorf("empty //gompher directive")
	}
	return "", "", fmt.Errorf("unknown directive: %q", word)
}

// validClauses defines the strict compliance mapping for OpenMP directives.
// Contextless or synchronization directives accept no clauses and are omitted here.
var validClauses = map[DirectiveKind][]ClauseKind{
	DirParallel: {
		ClausePrivate, ClauseFirstPrivate, ClauseShared, ClauseReduction,
		ClauseNumThreads, ClauseIf,
	},
	DirFor: {
		ClausePrivate, ClauseFirstPrivate, ClauseLastPrivate, ClauseShared,
		ClauseReduction, ClauseSchedule, ClauseNowait,
	},
	DirParallelFor: {
		ClausePrivate, ClauseFirstPrivate, ClauseLastPrivate, ClauseShared,
		ClauseReduction, ClauseSchedule, ClauseNumThreads, ClauseIf,
	},
	DirSections: {
		ClausePrivate, ClauseFirstPrivate, ClauseLastPrivate, ClauseShared,
		ClauseReduction, ClauseNowait,
	},
	DirParallelSections: {
		ClausePrivate, ClauseFirstPrivate, ClauseLastPrivate, ClauseShared,
		ClauseReduction, ClauseNumThreads, ClauseIf,
	},
	DirSingle: {
		ClausePrivate, ClauseFirstPrivate, ClauseNowait,
	},
	DirTask: {
		ClausePrivate, ClauseFirstPrivate, ClauseShared, ClauseDepend, ClauseIf,
	},
	DirTaskloop: {
		ClausePrivate, ClauseFirstPrivate, ClauseLastPrivate, ClauseShared,
		ClauseReduction, ClauseGrainsize, ClauseNogroup,
	},
}

// validateClauses cross-references extracted clauses against the validClauses map,
// enforcing structural rules before the AST mutation phase begins.
func validateClauses(kind DirectiveKind, clauses []Clause) error {
	allowed, exists := validClauses[kind]

	if !exists {
		if len(clauses) > 0 {
			return fmt.Errorf("directive %q accepts no clauses", kind)
		}
		return nil
	}

	for _, clause := range clauses {
		ck := clause.clauseKind()
		found := false
		for _, a := range allowed {
			if ck == a {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("directive %q does not accept clause %q", kind, ck)
		}
	}

	return nil
}

// formatPos renders a token position as file:line (or line N when the parser
// was given no filename).
func formatPos(fset *token.FileSet, p token.Pos) string {
	pos := fset.Position(p)
	if pos.Filename != "" {
		return fmt.Sprintf("%s:%d", pos.Filename, pos.Line)
	}
	return fmt.Sprintf("line %d", pos.Line)
}
