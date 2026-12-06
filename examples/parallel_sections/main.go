// Demonstrates parallel sections: three independent media jobs run at the same
// time, each section runs exactly once, and the results are reported in a fixed
// order after the construct completes.
package main

import (
	"fmt"
	"time"
)

var (
	videoReady     bool
	audioReady     bool
	subtitlesReady bool
)

func decodeVideo() {
	time.Sleep(40 * time.Millisecond)
	videoReady = true
}

func decodeAudio() {
	time.Sleep(20 * time.Millisecond)
	audioReady = true
}

func loadSubtitles() {
	time.Sleep(10 * time.Millisecond)
	subtitlesReady = true
}

func main() {
	//gompher parallel sections
	{
		//gompher section
		{
			decodeVideo()
		}

		//gompher section
		{
			decodeAudio()
		}

		//gompher section
		{
			loadSubtitles()
		}
	}

	fmt.Println("video ready:    ", videoReady)
	fmt.Println("audio ready:    ", audioReady)
	fmt.Println("subtitles ready:", subtitlesReady)
	fmt.Println("all media ready")
}
