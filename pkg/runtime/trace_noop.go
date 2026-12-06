//go:build !gompher_trace

package runtime

// traceRegion is a zero-cost placeholder used when GompherMP is built without
// the gompher_trace tag. Both helpers are inlineable no-ops.
type traceRegion struct{}

func startTraceRegion(name string) traceRegion { return traceRegion{} }

func (traceRegion) end() {}
