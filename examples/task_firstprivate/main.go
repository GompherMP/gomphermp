// Demonstrates firstprivate on tasks spawned from a loop: without the clause,
// every task would observe the loop variable's final value.
package main

import "fmt"

func main() {
	results := make([]int, 5)

	//gompher taskgroup
	{
		for i := 0; i < 5; i++ {
			//gompher task firstprivate(i)
			{
				results[i] = i * i
			}
		}
	}

	fmt.Println("task squares:", results)
}
