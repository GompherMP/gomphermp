// The smallest parallel region: four threads execute the same block. A fixed
// team size keeps the number of greetings deterministic.
package main

import "fmt"

func main() {
	//gompher parallel num_threads(4)
	{
		fmt.Println("hello from the parallel team")
	}
	fmt.Println("all goroutines done")
}
