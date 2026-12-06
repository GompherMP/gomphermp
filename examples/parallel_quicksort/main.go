// Parallel divide-and-conquer quicksort.
//
// Each recursive call opens a taskgroup, spawns a task for a partition only
// when it is still large enough to be worth scheduling, and waits with
// taskwait. The result is checked against slices.Sort, including the exact
// element multiset (duplicates and all).
package main

import (
	"fmt"
	"slices"
)

const (
	dataSize = 200000
	cutoff   = 2048
)

func partition(data []int, lo, hi int) int {
	mid := lo + (hi-lo)/2
	pivot := data[mid]
	data[lo], data[mid] = data[mid], data[lo]

	i := lo
	for j := lo + 1; j < hi; j++ {
		if data[j] < pivot {
			i++
			data[i], data[j] = data[j], data[i]
		}
	}
	data[lo], data[i] = data[i], data[lo]
	return i
}

func parallelQuickSort(data []int) {
	var sortRange func(lo, hi int)

	sortRange = func(lo, hi int) {
		if hi-lo <= cutoff {
			slices.Sort(data[lo:hi])
			return
		}

		p := partition(data, lo, hi)

		//gompher taskgroup
		{
			//gompher task if(p-lo > cutoff)
			{
				sortRange(lo, p)
			}

			//gompher task if(hi-(p+1) > cutoff)
			{
				sortRange(p+1, hi)
			}

			//gompher taskwait
		}
	}

	sortRange(0, len(data))
}

func makeData() []int {
	data := make([]int, dataSize)
	for i := range data {
		// Deterministic, deliberately full of duplicates.
		data[i] = int((int64(i)*7919 + int64(i)*int64(i)*104729) % 100003)
	}
	return data
}

func main() {
	data := makeData()
	expected := slices.Clone(data)
	slices.Sort(expected)

	parallelQuickSort(data)

	fmt.Println("elements:       ", len(data))
	fmt.Println("sorted:         ", slices.IsSorted(data))
	fmt.Println("multiset exact: ", slices.Equal(data, expected))
}
