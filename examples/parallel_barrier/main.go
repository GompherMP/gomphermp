// Demonstrates an explicit barrier separating two worksharing phases.
//
// Phase 1 fills localData with a nowait loop, so the only thing that makes the
// writes visible to the whole team before phase 2 is the explicit barrier.
// Phase 2 then has every thread read the complete array and record its checksum.
package main

import "fmt"

const teamSize = 4

var localData [teamSize]int

func main() {
	checks := make([]int, teamSize)

	//gompher parallel num_threads(teamSize)
	{
		//gompher for nowait
		for i := 0; i < teamSize; i++ {
			localData[i] = i * 10
		}

		//gompher barrier

		//gompher for
		for i := 0; i < teamSize; i++ {
			sum := 0
			for _, v := range localData {
				sum += v
			}
			checks[i] = sum
		}
	}

	expected := 0
	for i := 0; i < teamSize; i++ {
		expected += i * 10
	}

	allSawFullArray := true
	for _, got := range checks {
		if got != expected {
			allSawFullArray = false
		}
	}

	fmt.Println("expected sum after barrier:", expected)
	fmt.Println("all workers observed the complete array:", allSawFullArray)
}
