// A multi-file package: the Sample and Summary types live in stats.go, while
// this file applies a guided parallel reduction over them.
//
// The code also imports the standard library's "runtime" package on purpose.
// Generated code uses a hygienic alias for the GompherMP runtime, so the two
// never collide.
package main

import (
	"fmt"
	"runtime"
)

func main() {
	samples := NewSamples(250000)

	sum := 0
	minVal := samples[0].Value
	maxVal := samples[0].Value

	//gompher parallel for schedule(guided, 64) reduction(+:sum) reduction(min:minVal) reduction(max:maxVal)
	for _, s := range samples {
		sum += s.Value
		if s.Value < minVal {
			minVal = s.Value
		}
		if s.Value > maxVal {
			maxVal = s.Value
		}
	}

	got := Summarize(samples, sum, minVal, maxVal)
	want := SequentialSummary(samples)

	fmt.Println("samples:            ", got.Count)
	fmt.Println("sum:                ", got.Sum, "(want", want.Sum, ")")
	fmt.Println("min/max:            ", got.Min, got.Max, "(want", want.Min, want.Max, ")")
	fmt.Printf("mean:                %.4f\n", got.Mean)
	fmt.Println("matches sequential: ", got.Equal(want))
	fmt.Println("stdlib runtime works:", runtime.NumCPU() > 0)
}
