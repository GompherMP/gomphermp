// Demonstrates atomic updates, writes and reads on shared variables. The team
// size is fixed so the final counter has a deterministic value.
package main

import "fmt"

const workers = 4

func main() {
	var counter int
	var flag int

	//gompher parallel num_threads(workers)
	{
		//gompher atomic update
		counter++

		//gompher atomic write
		flag = 1
	}

	var snapshot int
	//gompher atomic read
	snapshot = flag

	fmt.Println("counter:", counter) // workers
	fmt.Println("flag:", snapshot)   // 1
}
