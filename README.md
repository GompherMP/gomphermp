# GompherMP

GompherMP is a source-to-source compiler that brings OpenMP-style structured
parallelism to Go. You annotate ordinary Go with `//gompher` comment directives;
the compiler rewrites the program into plain Go that calls the GompherMP runtime,
so it still builds and runs with the standard Go toolchain.

The runtime and compiler are designed around explicit execution context rather
than goroutine-local state: generated code passes `*runtime.Thread` and
`*runtime.TaskScope` handles directly, and the compiler resolves names and types
with `go/types`.

## Repository layout

| Path | Purpose |
|---|---|
| `cmd/gompher` | Command-line interface (`build`, `run`, `test`, `check`, `transpile`). |
| `internal/parser` | Extracts directives and clauses, validates placement. |
| `internal/analyzer` | Static checker for validation errors and unsynchronized shared writes. |
| `internal/transformer` | Type-checks and rewrites annotated Go into runtime calls. |
| `internal/printer` | Emits gofmt-canonical Go while preserving comments and build tags. |
| `pkg/runtime` | Parallel regions, worksharing, tasks, dependencies, atomics. |
| `examples` | Runnable programs, including realistic end-to-end patterns. |
| `benchmarks` | Sequential / hand-written / GompherMP benchmark comparisons. |
| `docs/specs` | Formal directive and CLI specifications. |

## Requirements

- Go **1.22.2** or newer.
- No third-party dependencies.

## Installation

```bash
make build                 # produces ./gompher
# or
go build -o gompher ./cmd/gompher
```

Put `gompher` on `PATH` if you want to invoke it from anywhere.

## Command line

The CLI transpiles a package in place through Go's `-overlay` mechanism: the
original source tree is never modified, sibling files stay in the same package,
and ordinary Go flags such as `-race`, `-tags`, `-o` and `-run` keep working.

| Command | Purpose |
|---|---|
| `gompher build [go flags] <target>` | Transpile and compile a package or file. |
| `gompher run [go flags] <target>` | Transpile and run immediately. |
| `gompher test [go flags] <target>` | Transpile package files and run `go test`. |
| `gompher check [--strict] [--json] <target>` | Statically check directives and flag unsynchronized shared writes. |
| `gompher transpile <target>` | Emit the rewritten Go source without compiling. |

Typical usage:

```bash
./gompher run ./examples/parallel_stencil
./gompher run -race ./examples/parallel_quicksort
./gompher build -o ./bin/tool ./cmd/mytool
./gompher build -tags gompher_trace ./examples/parallel_stencil
./gompher test -race ./...
./gompher check --strict ./examples/... ./benchmarks/...
./gompher transpile ./examples/multi_file_pkg
```

Default team size respects `GOMPHER_NUM_THREADS`, falling back to `OMP_NUM_THREADS` and `runtime.GOMAXPROCS(0)`.

A directive is a `//gompher` comment immediately above the statement it
annotates:

```go
sum := 0
//gompher parallel for reduction(+:sum) schedule(guided, 64)
for i, v := range values {
	sum += i * v
}
fmt.Println(sum)
```

A directive attaches to the statement that follows it, and only one directive
may annotate a given statement. Worksharing directives (`for`, `sections`,
`single`, `master`, `barrier`) must sit inside a `parallel` region, and every
`section` must be a direct child of a `sections` block.

## Directives

| Directive | Target | Notes |
|---|---|---|
| `parallel` | block | Creates a team; supports `num_threads`, `if`, and data-sharing/reduction clauses. |
| `for` | canonical `for` or `for ... range` | Distributes work over an existing team; `schedule`, `nowait` apply. |
| `parallel for` | canonical `for` or `for ... range` | Combined region + worksharing loop; also accepts `num_threads` and `if`. |
| `sections` / `section` | block(s) inside a region | Each `section` block runs exactly once. |
| `parallel sections` | block(s) | Combined region + sections. |
| `single` | block | One team member executes the block; implicit barrier unless `nowait`. |
| `master` | block | Thread 0 executes the block; no implicit barrier. |
| `critical` / `critical(name)` | block | Mutual exclusion; distinct names do not contend. |
| `barrier` | point directive | Team rendezvous. |
| `atomic [read\|write\|update]` | assignment / `++` / `--` | Typed helpers for `int`, `int32`, `int64`, `uint`, `uint32`, `uint64`, `uintptr`, `float32`, `float64`. |
| `task` | block | Asynchronous task; supports `depend`, `if`, and data-sharing clauses. |
| `taskwait` | point directive | Wait for direct child tasks. |
| `taskgroup` | block | Wait for the entire descendant task subtree. |
| `taskloop` | canonical `for` or `for ... range` | Split iterations into task grains; supports `grainsize` and `nogroup`. |

### Clauses

| Clause | Meaning |
|---|---|
| `private(x, y)` | Fresh per-thread/per-task copy, zero-valued. |
| `firstprivate(x)` | Per-thread/per-task copy initialized from the outer value. |
| `lastprivate(x)` | Private copy; the sequentially last iteration's value is written back. |
| `shared(x, y)` | One value shared by the team or task group. |
| `reduction(op: x, y)` | Private accumulators folded back with `+`, `-`, `*`, `&`, `\|`, `^`, `&&`, `\|\|`, `max`, or `min`. |
| `schedule(static\|dynamic\|guided [, chunk])` | Iteration distribution policy for loop constructs. |
| `num_threads(n)` | Team size for a parallel region. |
| `if(cond)` | Serialize the construct when `cond` is false. |
| `nowait` | Suppress the implicit barrier of a worksharing construct. |
| `nogroup` | Create a taskloop without an implicit enclosing taskgroup. |
| `depend(in\|out\|inout: expr, ...)` | Data-flow ordering between sibling tasks; expressions may be variables, fields, pointers, or indexed elements. |
| `grainsize(n)` | Minimum task-loop grain size. |

Loop directives accept the canonical form

```go
for v := lb; v relop bound; v++   // or v--, v += step, v -= step
```

with `relop` one of `<`, `<=`, `>`, `>=`, and any supported `for ... range`
sequence (integer values, strings, slices, arrays, and pointers to arrays).
Ranges over maps and channels are rejected because they are not deterministic.

## Runtime and compiler guarantees

- **Explicit context, zero goroutine-local storage.** Generated code passes
  `*Thread` and `*TaskScope` handles directly. The runtime never calls
  `runtime.Stack`, never parses goroutine IDs, and keeps no global team/task
  maps. A nil `*Thread` or `*TaskScope` degrades safely to sequential behavior.
- **Deadlock-free elastic pool.** Thread 0 runs on the calling goroutine; extra
  workers come from an idle stack or are spawned on demand. Concurrent regions
  never wait for workers owned by another region.
- **Chase-Lev work-stealing + work-helping task scheduler.** Each task worker owns
  a lock-free Chase-Lev deque (LIFO local push/pop, FIFO random stealing) backed
  by a global injection queue. A goroutine waiting in `taskwait`, `taskgroup` or
  a barrier actively helps execute ready tasks, so deep divide-and-conquer trees
  and large taskloops run with bounded goroutines and zero deadlocks.
- **Static data-race linting (`gompher check`).** Uses `go/types` to flag
  unsynchronized writes to outer-scope shared variables (`GOMPHER101`) and
  validation errors (`GOMPHER001`) before compiling, while recognizing safe
  induction-indexed writes, `reduction`, `private`, `critical`, `atomic`,
  `single`, `master`, disjoint `sections`, and `depend(out|inout)`.
- **Optional `runtime/trace` instrumentation (`-tags gompher_trace`).** Emits
  `gompher:*` trace regions for `go tool trace` with zero overhead when the tag
  is omitted.
- **Sibling-scoped, event-driven dependencies.** Each task scope owns its own
  dependency table. Readiness is tracked with pending counters and successor
  lists, not one blocked goroutine per edge. Finished readers/writers are pruned
  eagerly, including on panic paths.
- **Single-pass lexical type resolution.** `TransformPackage` type-checks all
  files of a package together with `go/types`, so directives can use structs,
  named types, and variables declared in sibling files.
- **Panic propagation without barrier deadlocks.** A panicking worker poisons the
  barrier, wakes every waiter, stops new waits, and the first panic is re-raised
  on the calling goroutine after the team has drained.
- **Comment and build-tag preservation.** The printer removes only `//gompher`
  lines; package docs, ordinary comments, `//go:build`, `//go:embed`,
  `//go:generate` and cgo preambles are preserved.
- **Hygienic imports.** Generated code uses reserved `__gompher_*` aliases, so a
  user `import "runtime"` or `import "sync"` never collides with the runtime.

## Examples

The `examples` tree is intended to be run, not just read:

```bash
for d in examples/*/; do
  ./gompher run -race "./$d"
done
```

Highlights:

- `parallel_stencil` — long-lived Jacobi heat-diffusion region with a static
  worksharing loop, maximum reduction, `single`, barriers, convergence checking,
  symmetry and heat-conservation verification.
- `task_dag_pipeline` — three-stage blocked pipeline whose stages are wired by
  `depend(out/in/inout: ...)` and compared exactly with a sequential reference.
- `parallel_quicksort` — recursive divide-and-conquer quicksort using
  `taskgroup`, conditional `task if(...)`, and `taskwait`, checked against
  `slices.Sort` and the exact element multiset.
- `multi_file_pkg` — a two-file `package main` where `stats.go` defines `Sample`
  and `Summary`; `main.go` performs a guided `for ... range` reduction over them
  while importing the standard library's `runtime` package.
- `parallel_for_range` — a genuine `for i, v := range` worksharing loop.
- `parallel_barrier`, `parallel_sections`, `parallel_sections_reduction`,
  `parallel_atomic`, `parallel_private`, `parallel_phases`,
  `parallel_schedule`, `parallel_lastprivate`, `parallel_reduction`.
- `task_hello`, `task_firstprivate`, `task_private`, `task_shared`,
  `task_pipeline`, `taskgroup_fanout`, `taskloop_sum`.

## Benchmarks

Each benchmark contains a sequential reference, a hand-written goroutine
version, and a GompherMP version, and reports `correct=true/true` when the
parallel results match the reference.

```bash
make build
./benchmarks/run.sh ./gompher benchmark_results.csv
```

The suite covers `matmul`, `prefixsum`, `mergesort`, `heavyreduce`, `sections`,
`quicksort`, `pipeline`, `nqueens`, `montecarlo`, and `reduce`.

## Development

```bash
make deps                  # download dependencies
make build                 # build ./gompher
go test -race ./...        # parser, transformer, printer, runtime
go vet ./...
```

## Authors

- Jorge David Alejandro Contreras
- Patricia Natividad Cántaro Márquez
