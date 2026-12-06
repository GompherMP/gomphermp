package parser

import "go/ast"

// ClauseKind identifies the type of an OpenMP clause.
type ClauseKind string

const (
	ClausePrivate      ClauseKind = "private"
	ClauseFirstPrivate ClauseKind = "firstprivate"
	ClauseLastPrivate  ClauseKind = "lastprivate"
	ClauseShared       ClauseKind = "shared"
	ClauseReduction    ClauseKind = "reduction"
	ClauseSchedule     ClauseKind = "schedule"
	ClauseDepend       ClauseKind = "depend"
	ClauseGrainsize    ClauseKind = "grainsize"
	ClauseNumThreads   ClauseKind = "num_threads"
	ClauseIf           ClauseKind = "if"
	ClauseNowait       ClauseKind = "nowait"
	ClauseNogroup      ClauseKind = "nogroup"
)

// The unexported method clauseKind() follows the same pattern as go/ast.
// Only types defined inside this package can implement Clause.
// In the transformer, clauses are accessed via type switch:
type Clause interface {
	clauseKind() ClauseKind
}

// PrivateClause represents private(x, y, z).
// Each goroutine receives its own uninitialized copy of each variable in Vars.
type PrivateClause struct{ Vars []string }

func (c PrivateClause) clauseKind() ClauseKind { return ClausePrivate }

// FirstPrivateClause represents firstprivate(x, y).
// Like PrivateClause but each copy is initialized with the original value
// before the goroutine enters the parallel region or task.
type FirstPrivateClause struct{ Vars []string }

func (c FirstPrivateClause) clauseKind() ClauseKind { return ClauseFirstPrivate }

// LastPrivateClause represents lastprivate(x).
// Like PrivateClause but the copy belonging to the last sequential iteration
// or lexically last section is written back to the original variable when done.
type LastPrivateClause struct{ Vars []string }

func (c LastPrivateClause) clauseKind() ClauseKind { return ClauseLastPrivate }

// SharedClause represents shared(x, y).
// All goroutines access the same memory location for each variable in Vars.
type SharedClause struct{ Vars []string }

func (c SharedClause) clauseKind() ClauseKind { return ClauseShared }

// ReductionClause represents reduction(op:x, y).
// Creates private copies initialized to the operator's neutral value,
// then combines them into the original variable at the end.
// Operator is one of: +, -, *, &, |, ^, &&, ||, max, min.
type ReductionClause struct {
	Operator string
	Vars     []string
}

func (c ReductionClause) clauseKind() ClauseKind { return ClauseReduction }

// ScheduleClause represents schedule(kind) or schedule(kind, chunk_size).
// Kind is one of "static", "dynamic" or "guided". ChunkSize holds the raw
// source text of the optional chunk expression (empty when omitted) and
// ChunkExpr its parsed form, so the transformer never has to re-parse it.
type ScheduleClause struct {
	Kind      string
	ChunkSize string
	ChunkExpr ast.Expr
}

func (c ScheduleClause) clauseKind() ClauseKind { return ClauseSchedule }

// DependClause represents depend(type: x, y).
// Type is one of "in", "out" or "inout". Vars holds the raw source text of
// each dependency expression, while Exprs holds the same items parsed into
// real Go AST expressions (x, a[i], s.field, *p, ...).
type DependClause struct {
	Type  string
	Vars  []string
	Exprs []ast.Expr
}

func (c DependClause) clauseKind() ClauseKind { return ClauseDepend }

// GrainsizeClause represents grainsize(n).
// Size holds the raw source text and Expr the parsed expression.
type GrainsizeClause struct {
	Size string
	Expr ast.Expr
}

func (c GrainsizeClause) clauseKind() ClauseKind { return ClauseGrainsize }

// NumThreadsClause represents num_threads(n).
// Raw holds the raw source text and Expr the parsed expression.
type NumThreadsClause struct {
	Raw  string
	Expr ast.Expr
}

func (c NumThreadsClause) clauseKind() ClauseKind { return ClauseNumThreads }

// IfClause represents if(condition).
// Raw holds the raw source text and Expr the parsed expression.
type IfClause struct {
	Raw  string
	Expr ast.Expr
}

func (c IfClause) clauseKind() ClauseKind { return ClauseIf }

// NowaitClause represents nowait.
// Suppresses the implicit barrier at the end of a worksharing construct.
type NowaitClause struct{}

func (c NowaitClause) clauseKind() ClauseKind { return ClauseNowait }

// NogroupClause represents nogroup.
// Suppresses the implicit taskgroup at the end of a taskloop construct.
type NogroupClause struct{}

func (c NogroupClause) clauseKind() ClauseKind { return ClauseNogroup }
