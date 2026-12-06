// Demonstrates asynchronous tasks with sleeps. The taskgroup waits for every
// task, so the completion count is deterministic even though the tasks overlap.
package main

import (
	"fmt"
	"time"
)

const taskCount = 3

func main() {
	done := make([]bool, taskCount)

	//gompher taskgroup
	{
		for i := 0; i < taskCount; i++ {
			//gompher task firstprivate(i)
			{
				time.Sleep(time.Duration(taskCount-i) * 10 * time.Millisecond)
				done[i] = true
			}
		}
	}

	completed := 0
	for _, v := range done {
		if v {
			completed++
		}
	}

	fmt.Println("tasks completed:", completed)
	fmt.Println("all tasks finished")
}
