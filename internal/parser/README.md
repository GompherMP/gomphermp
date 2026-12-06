# Parser

The parser is the compiler frontend for GompherMP. It takes raw Go source code as input, builds a standard Go Abstract Syntax Tree (AST), and extracts all `//gompher` pragma directives (pairing each one with the Go syntax node it annotates).

The output is a `ParseResult` that the transformer consumes to rewrite the source into concurrent Go code.

---

## Pipeline

```
 Raw Go source
        |
        v
 go/parser.ParseFile()  (with ParseComments)
        |
        v
 Collect statements, function bodies and statement-list containers
        |
        v
 Scan comment groups in source order
        For each //gompher line:
          - point directives (barrier, taskwait): record the enclosing container
          - all other directives: attach to the next statement, enforcing adjacency
        |
        v
 Semantic validation
          - target node kind compatibility (block / loop / atomic statement)
          - point directives must sit directly inside a function body
          - sections/section hierarchy
          - clause syntax and per-directive clause allowances
        |
        v
 Sort by source line
        |
        v
 ParseResult{ FileSet, File, []AnnotatedNode }
```

---

## Entry points

| Function | Description |
|---|---|
| `Parse(filename string, src any) (*ParseResult, error)` | Convenience wrapper that allocates its own `*token.FileSet`. `filename` is used for error messages only. |
| `ParseFile(fset *token.FileSet, filename string, src any) (*ParseResult, error)` | Parses using the caller's `FileSet`, so several files of one package share comparable `token.Pos` values. |

Errors are reported as `file:line: message` (or `line N: message` when no filename is supplied).

---

## Key Types

### `ParseResult`

| Field | Type | Description |
|---|---|---|
| `FileSet` | `*token.FileSet` | Spatial index mapping token positions to source file locations |
| `File` | `*ast.File` | Root node of the full Go AST |
| `Nodes` | `[]AnnotatedNode` | All extracted GompherMP directives, in source order |

### `AnnotatedNode`

| Field | Type | Description |
|---|---|---|
| `Directive` | `Directive` | The parsed directive (e.g. `ParallelDirective`, `ForDirective`) |

### `Directive`

An interface implemented by all 15 directive types, each embedding a `pos` (source position and line number).

| Directive | Target | Accepted clauses |
|---|---|---|
| `ParallelDirective` (`Node`) | `*ast.BlockStmt` | private, firstprivate, shared, reduction, num_threads, if |
| `ForDirective` (`Target`) | `*ast.ForStmt` / `*ast.RangeStmt` | private, firstprivate, lastprivate, shared, reduction, schedule, nowait |
| `ParallelForDirective` (`Target`) | `*ast.ForStmt` / `*ast.RangeStmt` | private, firstprivate, lastprivate, shared, reduction, schedule, num_threads, if |
| `SectionsDirective` (`Node`) | `*ast.BlockStmt` | private, firstprivate, lastprivate, shared, reduction, nowait |
| `ParallelSectionsDirective` (`Node`) | `*ast.BlockStmt` | private, firstprivate, lastprivate, shared, reduction, num_threads, if |
| `SectionDirective` (`Node`) | `*ast.BlockStmt` | none |
| `SingleDirective` (`Node`) | `*ast.BlockStmt` | private, firstprivate, nowait |
| `MasterDirective` (`Node`) | `*ast.BlockStmt` | none |
| `CriticalDirective` (`Node`) | `*ast.BlockStmt` | optional `(name)` only |
| `BarrierDirective` (`Container`) | none (`*ast.BlockStmt` / `*ast.CaseClause` / `*ast.CommClause`) | none |
| `AtomicDirective` (`Node`) | `*ast.AssignStmt` / `*ast.IncDecStmt` | optional `read`, `write`, `update` |
| `TaskDirective` (`Node`) | `*ast.BlockStmt` | private, firstprivate, shared, depend, if |
| `TaskwaitDirective` (`Container`) | none (`*ast.BlockStmt` / `*ast.CaseClause` / `*ast.CommClause`) | none |
| `TaskgroupDirective` (`Node`) | `*ast.BlockStmt` | none |
| `TaskloopDirective` (`Target`) | `*ast.ForStmt` / `*ast.RangeStmt` | private, firstprivate, lastprivate, shared, reduction, grainsize, nogroup |

Loop directives expose `ForStmt()` and `RangeStmt()` helpers that return the attached node of each kind (one is non-nil). `BarrierDirective` and `TaskwaitDirective` record their enclosing statement list in `Container` so the transformer can splice the runtime call reliably.

---

### `Clause`

Clauses are the arguments attached to a directive.

| Clause | Syntax | Fields |
|---|---|---|
| `PrivateClause` | `private(x, y)` | `Vars []string` |
| `FirstPrivateClause` | `firstprivate(x)` | `Vars []string` |
| `LastPrivateClause` | `lastprivate(x)` | `Vars []string` |
| `SharedClause` | `shared(x, y)` | `Vars []string` |
| `ReductionClause` | `reduction(+:sum)` | `Operator string`, `Vars []string` |
| `ScheduleClause` | `schedule(static, 4)` | `Kind string`, `ChunkSize string`, `ChunkExpr ast.Expr` |
| `DependClause` | `depend(in:x, a[i])` | `Type string`, `Vars []string`, `Exprs []ast.Expr` |
| `GrainsizeClause` | `grainsize(8)` | `Size string`, `Expr ast.Expr` |
| `NumThreadsClause` | `num_threads(4)` | `Raw string`, `Expr ast.Expr` |
| `IfClause` | `if(n > 0)` | `Raw string`, `Expr ast.Expr` |
| `NowaitClause` | `nowait` | none |
| `NogroupClause` | `nogroup` | none |

Reduction operators: `+`, `-`, `*`, `&`, `|`, `^`, `&&`, `||`, `max`, `min`.

---

## Clause parsing rules

- **Whitespace**: tabs and spaces are accepted anywhere whitespace is allowed (`//gompher\tparallel`, `schedule(dynamic,  4)`).
- **Balanced parentheses**: clause arguments are scanned with a balanced-paren scanner, so nested expressions work: `schedule(dynamic, len(a)/2)`, `grainsize((n+1)/2)`, `num_threads(runtime.NumCPU())`, `if(n > 1000 && (a || b))`.
- **Expressions**: `schedule` chunk, `grainsize`, `num_threads` and `if` bodies are parsed with `go/parser.ParseExpr`; both the raw text and the `ast.Expr` are stored. Invalid Go is rejected immediately.
- **Variable lists**: `private`, `firstprivate`, `lastprivate`, `shared` and `reduction` reject empty lists (`private()`, `private(,)`, `private(x, )`) and non-identifier names (`123`, `for`, `_`).
- **depend**: each item is parsed with `go/parser.ParseExpr` (supporting `x`, `a[i]`, `s.field`, `*p`, ...) and stored in both `Vars` and `Exprs`. The compact `depend(in: a, out: b)` shorthand yields one clause per group.
- **Duplicate single-occurrence clauses** (`schedule`, `grainsize`, `num_threads`, `if`, `nowait`, `nogroup`) are rejected.
- **critical**: `critical` or `critical(validIdent)` only.
- **Trailing tokens** after a clause or directive are rejected.

---

## Directive placement rules

- A node directive must be on the line directly above its target. Plain comment lines between the directive and the target are allowed; a blank line detaches the directive and is rejected.
- `section` must be a **direct child statement** of a `sections` / `parallel sections` block. Every direct child of such a block must itself be a `section` (nothing is silently dropped), and a `section` nested inside an `if`/`for` within `sections` is rejected.
- `barrier` and `taskwait` must appear directly inside a function body (in a block, case clause or communication clause); package scope and `struct` bodies are rejected.
- `atomic` accepts only `*ast.AssignStmt` and `*ast.IncDecStmt`.
- Only one `//gompher` directive may annotate a given statement.

---

## Running tests

```bash
go test -race -v ./internal/parser/...
go vet ./internal/parser/...
```
