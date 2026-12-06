// 2D Jacobi heat diffusion on an insulated grid.
//
// The same 5-point stencil is run twice: once sequentially to produce a
// reference, and once with a long-lived parallel region that keeps the team
// together across thousands of iterations. The static worksharing loop uses a
// private max reduction for each thread's largest per-cell change, a critical
// section folds those partials into one global maximum, a single thread
// advances the iteration and checks convergence, and an explicit barrier
// publishes the swap to the whole team.
//
// Because the boundaries reflect heat back into the grid, the total heat is
// conserved. The initial hot spot is left/right symmetric, so the final grid
// must stay symmetric as well.
package main

import (
	"fmt"
	"math"
)

const (
	gridSize      = 64
	maxIterations = 50000
	tolerance     = 1e-7
	teamSize      = 4
)

func newGrid() [][]float64 {
	grid := make([][]float64, gridSize)
	for i := range grid {
		grid[i] = make([]float64, gridSize)
	}
	// A symmetric hot block in the centre of an otherwise cold grid.
	for i := gridSize/2 - 8; i < gridSize/2+8; i++ {
		for j := gridSize/2 - 8; j < gridSize/2+8; j++ {
			grid[i][j] = 100
		}
	}
	return grid
}

func copyGrid(src [][]float64) [][]float64 {
	dst := make([][]float64, len(src))
	for i := range src {
		dst[i] = append([]float64(nil), src[i]...)
	}
	return dst
}

func emptyGrid() [][]float64 {
	grid := make([][]float64, gridSize)
	for i := range grid {
		grid[i] = make([]float64, gridSize)
	}
	return grid
}

func jacobiStep(cur, next [][]float64) float64 {
	maxDiff := 0.0
	for i := 0; i < gridSize; i++ {
		up := i - 1
		if up < 0 {
			up = 0
		}
		down := i + 1
		if down >= gridSize {
			down = gridSize - 1
		}
		for j := 0; j < gridSize; j++ {
			left := j - 1
			if left < 0 {
				left = 0
			}
			right := j + 1
			if right >= gridSize {
				right = gridSize - 1
			}

			// Reflected boundaries model perfect insulation: no heat leaves.
			v := (cur[i][j] + cur[up][j] + cur[down][j] + cur[i][left] + cur[i][right]) / 5.0
			next[i][j] = v

			if d := math.Abs(v - cur[i][j]); d > maxDiff {
				maxDiff = d
			}
		}
	}
	return maxDiff
}

func jacobiSequential(cur, next [][]float64) ([][]float64, int) {
	iters := 0
	for iters < maxIterations {
		diff := jacobiStep(cur, next)
		cur, next = next, cur
		iters++
		if diff < tolerance {
			break
		}
	}
	return cur, iters
}

func gridSum(grid [][]float64) float64 {
	sum := 0.0
	for i := range grid {
		for _, v := range grid[i] {
			sum += v
		}
	}
	return sum
}

func gridSymmetric(grid [][]float64) bool {
	for i := range grid {
		for j := 0; j < gridSize/2; j++ {
			if math.Abs(grid[i][j]-grid[i][gridSize-1-j]) > 1e-12 {
				return false
			}
		}
	}
	return true
}

func maxGridDifference(a, b [][]float64) float64 {
	maxDiff := 0.0
	for i := range a {
		for j := range a[i] {
			if d := math.Abs(a[i][j] - b[i][j]); d > maxDiff {
				maxDiff = d
			}
		}
	}
	return maxDiff
}

func main() {
	initial := newGrid()
	seqCur := copyGrid(initial)
	seqNext := emptyGrid()
	seqFinal, seqIters := jacobiSequential(seqCur, seqNext)

	cur := copyGrid(initial)
	next := emptyGrid()
	converged := false
	iters := 0
	globalMax := 0.0
	maxDiff := 0.0

	//gompher parallel num_threads(teamSize) private(maxDiff)
	{
		for !converged && iters < maxIterations {
			// maxDiff is private: this thread's reduction accumulator.
			maxDiff = 0

			//gompher for reduction(max:maxDiff) schedule(static)
			for i := 0; i < gridSize; i++ {
				up := i - 1
				if up < 0 {
					up = 0
				}
				down := i + 1
				if down >= gridSize {
					down = gridSize - 1
				}
				for j := 0; j < gridSize; j++ {
					left := j - 1
					if left < 0 {
						left = 0
					}
					right := j + 1
					if right >= gridSize {
						right = gridSize - 1
					}

					v := (cur[i][j] + cur[up][j] + cur[down][j] + cur[i][left] + cur[i][right]) / 5.0
					next[i][j] = v

					if d := math.Abs(v - cur[i][j]); d > maxDiff {
						maxDiff = d
					}
				}
			}

			// Fold the per-thread maxima into one global maximum.
			//gompher critical(hotspotMax)
			{
				if maxDiff > globalMax {
					globalMax = maxDiff
				}
			}

			//gompher barrier

			//gompher single nowait
			{
				cur, next = next, cur
				iters++
				converged = globalMax < tolerance
				globalMax = 0
			}

			//gompher barrier
		}
	}

	// The private copy is only live inside the region.
	_ = maxDiff

	initialHeat := gridSum(initial)
	seqHeat := gridSum(seqFinal)
	parHeat := gridSum(cur)
	conservationError := math.Abs(parHeat-initialHeat) / initialHeat
	difference := maxGridDifference(seqFinal, cur)

	fmt.Printf("sequential iterations: %d\n", seqIters)
	fmt.Printf("parallel iterations:   %d\n", iters)
	fmt.Printf("max difference vs sequential: %.3e\n", difference)
	fmt.Printf("left/right symmetry:   %v\n", gridSymmetric(cur))
	fmt.Printf("heat conserved:        %v (relative error %.3e)\n", conservationError < 1e-12, conservationError)
	fmt.Printf("sequential heat error: %.3e\n", math.Abs(seqHeat-initialHeat)/initialHeat)
	fmt.Printf("matches sequential:    %v\n", difference < 1e-9)
}
