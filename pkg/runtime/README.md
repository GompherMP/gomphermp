# Runtime

`pkg/runtime` is the concurrency backbone of GompherMP. The transformer emits
calls into this package for every `//gompher` directive. The runtime provides:

- parallel regions with an elastic, deadlock-free worker pool;
- OpenMP-style worksharing constructs (`for`, `sections`, `single`, `master`);
- task parallelism with `taskwait`, `taskgroup`, `taskloop` and event-driven
  `depend` ordering;
- low-contention barriers and named/anonymous `critical` sections;
- portable atomic helpers for every Go numeric type.

The previous proof-of-concept runtime recovered the current team and task from
the goroutine ID (`runtime.Stack`, `getGoroutineID`, global `teamMap`/`taskMap`).
That machinery is gone. Execution context is now passed explicitly through
`*Team`, `*Thread` and `*TaskScope`, so the runtime no longer has goroutine-local
storage, stack parsing, or a global map lookup on every operation.

---

## Architecture

### Explicit context

```
Parallel(numThreads, body func(*Thread))
        |
        +-- Thread{team, id, nthreads}          thread 0 = calling goroutine
        +-- Team{barrier, root TaskScope, ...}  shared by the region
        +-- TaskScope{parent, deps, counters}   explicit task tree node
```

`*Thread` is the handle passed to a region body. Every method is nil-safe: a nil
`*Thread` degrades to a one-thread sequential execution with no barrier. This
lets code use the same constructs outside a region without checking a global
goroutine table.

### Elastic worker pool

`Parallel` runs thread 0 directly on the calling goroutine, so a one-thread
region allocates no goroutine and performs no pool round trip. Threads
`1..numThreads-1` are taken from an idle stack. If the stack is empty - for
example because several `Parallel` calls run concurrently - a fresh worker is
spawned on demand. No `Parallel` call ever waits for a worker held by another
region, and no channel is ever closed while a caller might send on it.

When a worker finishes, it returns to the idle stack if the stack is below the
current `PoolSize`; otherwise it exits cleanly. `SetPoolSize` updates the target
atomically, wakes and drains excess idle workers, and is safe to call while
regions are running.

### Tasks and work-stealing

Every scheduler worker owns a Chase-Lev work-stealing deque
(`workDeque` in `deque.go`): a power-of-two ring of atomic task slots that grows
by 2x on demand. A task spawned from a worker-owned scope is pushed onto that
worker's LIFO end, giving excellent cache locality for recursive
divide-and-conquer work. Idle workers and helping waiters steal from the FIFO
end, so the oldest subtrees spread across the pool.

A small global injection queue (`taskScheduler.queue`) carries work from
external callers, the shared `Team.root` scope, and dependency releases. The
worker loop runs own-deque work first, checks the injection queue periodically
(every 61st pop, mirroring the Go scheduler) and whenever the deque is empty,
then steals from a pseudorandom offset across other deques before parking.

A goroutine that would otherwise block - in `Taskwait`, at the end of a
`Taskgroup`, or entering `Barrier` - first runs ready tasks itself, using its
own worker deque when it has one and otherwise stealing/helping. This gives two
important properties:

- recursive divide-and-conquer tasks (quicksort, mergesort, n-queens, ...) make
  progress at arbitrary depth without a dedicated goroutine per task;
- total goroutine count stays bounded even for `Taskloop` with millions of
  grains.

All shared deque slots and indices are `sync/atomic` operations. Producer/owner
push, owner pop and thief CAS follow the Chase-Lev protocol, so the deque is
race-free under `go test -race`, and a resize (grow) publishes a new ring with
`atomic.Pointer` while old buffers remain valid for concurrent thieves.

### Optional runtime/trace

Building with `-tags gompher_trace` instruments the key constructs with Go's
standard `runtime/trace` regions: `gompher:parallel`, `gompher:barrier`,
`gompher:for`, `gompher:sections`, `gompher:single`, `gompher:taskgroup`,
`gompher:taskwait`, `gompher:task` and `gompher:taskloop`. Without the tag the
helpers are inlineable no-ops, so there is no runtime or allocation overhead.

```bash
go test -tags gompher_trace ./pkg/runtime/...
# Build any program with the tag, run it under runtime/trace, then inspect the trace.
go build -tags gompher_trace ./...
```

### Per-construct work state

Each `*Thread` increments a private `workSeq` for every worksharing construct.
`Team.getWorkState(seq)` returns a dedicated cache-line-padded state block for
that invocation. Back-to-back `nowait` dynamic loops, sections and singles
therefore never share a counter or election flag. At a full barrier the team
recycles slots, because every thread has necessarily completed the same set of
constructs.

### Panic safety

Every worker recovers panics, records the first one, and poisons the team
barrier. Poisoned barriers wake all waiters immediately and make all future
waits return, so a failed thread never leaves its peers blocked. Once all
workers have exited, `Parallel` (and `Taskgroup`) re-panics the first captured
value on the calling goroutine.

---

## Public API

### Parallel regions - `parallel.go`

| Function | Purpose |
|---|---|
| `Parallel(numThreads int, body func(*Thread))` | Runs `body` on `numThreads` threads. `numThreads <= 0` uses `PoolSize()`. The caller is thread 0. Drains the root task subtree and re-panics the first panic. |
| `ParallelIf(cond bool, numThreads int, body func(*Thread))` | `Parallel` when `cond` is true; otherwise sequential one-thread execution that still drains its task scope. |
| `(*Thread).Parallel(numThreads int, body func(*Thread))` | Nested region, serialized into a fresh virtual one-thread team (OpenMP nested-disabled default). |
| `(*Thread).ParallelIf(cond bool, numThreads int, body func(*Thread))` | As above, with a condition. |

### Thread metadata and worksharing

| Method | Purpose |
|---|---|
| `ID() int` | This thread's index, `0..NumThreads-1`. |
| `NumThreads() int` | Team size (1 for a nil `*Thread`). |
| `TaskScope() *TaskScope` | The team's root task scope. |
| `Barrier()` | Wait for all team members and drain the root task subtree. Poison-aware. |
| `For(iterations int, sched Schedule, chunkSize int, nowait bool, body func(start, end int))` | Half-open `[start,end)` worksharing loop. `ScheduleStatic`, `ScheduleDynamic`, `ScheduleGuided`. |
| `Sections(nowait bool, sections ...func())` | Execute every block exactly once across the team. |
| `Single(nowait bool, body func())` | Execute `body` on exactly one thread. |
| `Master(body func())` | Execute `body` on thread 0 only (no barrier). |

`ScheduleStatic` uses contiguous blocks when `chunkSize <= 0`, and round-robin
chunks when `chunkSize > 0`. `ScheduleDynamic` defaults to chunk 1.
`ScheduleGuided` uses `max(minChunk, ceil(remaining/(2*teamSize)))`, with
`minChunk = 1` by default. All three paths use overflow-safe arithmetic, so
`math.MaxInt` iterations and/or chunk sizes are valid.

Top-level `Barrier()` is a no-op: outside a region there is no explicit team to
synchronize. Inside a region use `(*Thread).Barrier()`.

### Tasks - `task.go`, `depend.go`

| API | Purpose |
|---|---|
| `(*Thread).Task(body func(*TaskScope))` | Spawn an asynchronous child task. |
| `(*Thread).TaskIf(cond, body)` | Spawn when true; otherwise run synchronously. |
| `(*Thread).Taskwait()` | Wait for direct children of the thread's task scope. |
| `(*Thread).Taskgroup(body func(*TaskScope))` | Run `body` in a child scope and wait for its whole subtree. |
| `(*Thread).Taskloop(iterations, grainsize int, nogroup bool, body func(start,end int))` | Split into task grains; implicit group unless `nogroup`. |
| `NewTaskScope() *TaskScope` | Independent root scope for use outside a region. |
| `Taskgroup(body func(*TaskScope))` | Top-level task group. |
| `(*TaskScope).Task`, `TaskIf`, `TaskWithDepend`, `TaskWithDependIf`, `Taskwait`, `Taskgroup`, `Taskloop` | Same operations directly on an explicit scope. |

`Taskwait` prunes completed children from the scope, so a long
`Task`+`Taskwait` loop does not grow memory.

#### Dependencies

```go
var x int

Taskgroup(func(ts *TaskScope) {
    ts.TaskWithDepend([]Dep{Out(&x)}, func(*TaskScope) {
        x = 42
    })
    ts.TaskWithDepend([]Dep{In(&x)}, func(*TaskScope) {
        fmt.Println(x) // ordered after the writer
    })
})
```

- `In[T](*T)`, `Out[T](*T)`, `InOut[T](*T)` build dependency tokens.
- `DepKind` values: `DepIn`, `DepOut`, `DepInOut`.
- Dependencies are **sibling-scoped**: each `*TaskScope` owns its own table, so
  parent/child tasks and independent taskgroups never serialize against each
  other.
- Duplicate addresses in one dependency list are deduplicated and their modes
  merged (`In`+`Out` becomes `InOut`). A task can never depend on itself.
- Readiness is event-driven: `pendingDeps` plus a successor list, with no
  blocked goroutine per dependency edge.
- Finished readers/writers are pruned eagerly, including on panic paths.

### Synchronization - `sync.go`

| API | Purpose |
|---|---|
| `Critical(name string, body func())` | Mutual exclusion. Empty name uses a private anonymous mutex; named locks live in a `sync.Map` so different names run in parallel. |
| `Barrier()` | Top-level no-op. |

### Atomics - `atomic.go`

Every operation is safe on 32-bit and 64-bit platforms. `int`, `uint` and
`uintptr` dispatch on the compile-time word size; they never blindly cast an
`*int` to `*int64`.

| Types | Operations |
|---|---|
| `int`, `int32`, `int64` | `Add`, `Sub`, `Load`, `Store`, `And`, `Or`, `Xor`, `Mul`, `Div` |
| `uint`, `uint32`, `uint64`, `uintptr` | `Add`, `Sub`, `Load`, `Store`, `And`, `Or`, `Xor`, `Mul`, `Div` |
| `float32`, `float64` | `Add`, `Sub`, `Mul`, `Div`, `Load`, `Store` |

Example: `runtime.AtomicAddInt(&counter, 1)`,
`runtime.AtomicStoreInt(&flag, 1)`, `runtime.AtomicLoadInt(&flag)`.

Floating-point operations use CAS loops over `math.Float32bits` /
`math.Float64bits`.

---

## Pool configuration

```go
runtime.PoolSize()      // current target size
runtime.SetPoolSize(n)  // resize; n < 1 is clamped to 1
```

The default is `runtime.GOMAXPROCS(0)`. `SetPoolSize` is safe to call
concurrently with `Parallel`; excess idle workers are signalled to exit without
closing any channel.

---

## Tests and benchmarks

```bash
go test -race -count=2 -timeout=120s ./pkg/runtime/...
go test -race -tags gompher_trace -count=1 -timeout=120s ./pkg/runtime/...
go test -bench=. -benchmem -benchtime=100ms ./pkg/runtime/...
go vet ./pkg/runtime/...
go vet -tags gompher_trace ./pkg/runtime/...
```

The suite covers concurrent `Parallel` calls, `SetPoolSize` racing regions,
worker settlement, panic recovery in every construct, all schedules including
overflow cases, back-to-back `nowait` constructs, named critical-section
independence, task recursion, bounded task workers, dependency DAGs and pruning,
work-deque LIFO/FIFO ordering, dynamic growth, a 50,000-item single-owner /
8-thief exact-once stress test, trace-region emission under
`-tags gompher_trace`, and every typed atomic under concurrency.
