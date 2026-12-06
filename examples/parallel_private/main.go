// Demonstrates data-sharing clauses on a parallel region.
//
// firstprivate(base) gives each goroutine its own copy initialized to the outer
// value at the point of the construct. private(scratch) gives each goroutine a
// fresh zero-valued copy, leaving the outer scratch untouched. shared(total) is
// one variable shared by the whole team; concurrent writes are synchronized
// here with atomic.
package main

import "fmt"

func main() {
	base := 100
	total := 0
	scratch := -1

	//gompher parallel num_threads(4) firstprivate(base) private(scratch) shared(total)
	{
		scratch = base * 2 // reads the captured base, writes its own copy
		//gompher atomic update
		total += scratch
	}

	fmt.Println("base   (unchanged):", base)
	fmt.Println("scratch(unchanged):", scratch)
	fmt.Println("total  (summed)   :", total) // 4 * 200
}
