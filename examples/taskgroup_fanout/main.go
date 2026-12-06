// Demonstrates nested task groups: a task can create more tasks, and the
// enclosing taskgroup waits for the whole descendant tree.
package main

import "fmt"

func main() {
	done := make([]bool, 3)

	//gompher taskgroup
	{
		//gompher task
		{
			//gompher task
			{
				done[0] = true
			}
			//gompher task
			{
				done[1] = true
			}
		}

		//gompher task
		{
			done[2] = true
		}
	}

	completed := 0
	for _, v := range done {
		if v {
			completed++
		}
	}

	fmt.Println("nested tasks completed:", completed)
	fmt.Println("all work complete, including nested tasks")
}
