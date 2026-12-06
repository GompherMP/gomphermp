//go:build gompher_trace

package runtime

import (
	"context"
	"runtime/trace"
)

// traceRegion wraps a runtime/trace region so call sites can use the uniform
// defer startTraceRegion("gompher:...").end() pattern with the no-op build.
type traceRegion struct {
	r *trace.Region
}

func startTraceRegion(name string) traceRegion {
	return traceRegion{r: trace.StartRegion(context.Background(), name)}
}

func (tr traceRegion) end() {
	if tr.r != nil {
		tr.r.End()
	}
}
