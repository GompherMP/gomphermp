// Demonstrates the private clause on tasks: each task writes its own copy of
// result, and the outer variable is left unchanged.
package main

import "fmt"

func calculate(i int) int {
	return i * i
}

func main() {
	result := -1
	results := make([]int, 4)

	//gompher taskgroup
	{
		for i := 0; i < 4; i++ {
			//gompher task private(result) firstprivate(i)
			{
				result = calculate(i)
				results[i] = result
			}
		}
	}

	fmt.Println("task results:", results)
	fmt.Println("outer result unchanged:", result)
}
