// A three-stage blocked data-processing DAG.
//
// Each tile is independent, but the stages are coupled by real data flow:
//
//	stage A[i]  -->  stage B[i]  -->  accum
//
// The depend clauses let the runtime discover that all stage-A tiles may run in
// parallel, each stage-B tile waits only for its own stage-A tile, and the
// accumulation tasks serialize on accum. The result is compared with a plain
// sequential loop.
package main

import (
	"fmt"
	"slices"
)

const (
	tileCount = 32
	tileSize  = 1024
)

// tileEnergy computes an order-independent integer digest for one tile.
func tileEnergy(data []int64, tile int) int64 {
	start := tile * tileSize
	var energy int64
	for _, v := range data[start : start+tileSize] {
		energy += v * v
	}
	return energy
}

// tileScore is the second processing stage.
func tileScore(energy int64, tile int) int64 {
	return energy + int64((tile+1)*17)
}

func makeData() []int64 {
	data := make([]int64, tileCount*tileSize)
	for i := range data {
		data[i] = int64((i*37+i*i*11)%97 - 48)
	}
	return data
}

func sequential(data []int64) ([]int64, []int64, int64) {
	stageA := make([]int64, tileCount)
	stageB := make([]int64, tileCount)
	var accum int64
	for tile := 0; tile < tileCount; tile++ {
		stageA[tile] = tileEnergy(data, tile)
		stageB[tile] = tileScore(stageA[tile], tile)
		accum += stageB[tile]
	}
	return stageA, stageB, accum
}

func parallel(data []int64) ([]int64, []int64, int64) {
	stageA := make([]int64, tileCount)
	stageB := make([]int64, tileCount)
	var accum int64

	//gompher taskgroup
	{
		for i := 0; i < tileCount; i++ {
			//gompher task firstprivate(i) depend(out:stageA[i])
			{
				stageA[i] = tileEnergy(data, i)
			}
		}

		for i := 0; i < tileCount; i++ {
			//gompher task firstprivate(i) depend(in:stageA[i], out:stageB[i])
			{
				stageB[i] = tileScore(stageA[i], i)
			}
		}

		for i := 0; i < tileCount; i++ {
			//gompher task firstprivate(i) depend(in:stageB[i], inout:accum)
			{
				accum += stageB[i]
			}
		}
	}

	return stageA, stageB, accum
}

func checksum(values []int64) int64 {
	var sum int64
	for _, v := range values {
		sum += v
	}
	return sum
}

func main() {
	data := makeData()
	seqA, seqB, seqAccum := sequential(data)
	parA, parB, parAccum := parallel(data)

	fmt.Println("tiles:           ", tileCount)
	fmt.Println("stage A checksum:", checksum(parA), "(want", checksum(seqA), ")")
	fmt.Println("stage B checksum:", checksum(parB), "(want", checksum(seqB), ")")
	fmt.Println("accumulated:     ", parAccum, "(want", seqAccum, ")")
	fmt.Println("stage A exact:   ", slices.Equal(parA, seqA))
	fmt.Println("stage B exact:   ", slices.Equal(parB, seqB))
	fmt.Println("accum exact:     ", parAccum == seqAccum)
}
