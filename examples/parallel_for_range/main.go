// Demonstrates a real `for i, v := range ...` loop inside a parallel
// worksharing construct. Both the index and the value are bound per iteration,
// just like the sequential Go loop.
package main

import "fmt"

func main() {
	const N = 100

	values := make([]int, N)
	for i := range values {
		values[i] = i + 1
	}

	weighted := 0
	//gompher parallel for reduction(+:weighted)
	for i, v := range values {
		weighted += i * v
	}

	// sum(i*(i+1)) for i in [0,100) = 333300.
	fmt.Println("weighted sum over range =", weighted)
}
