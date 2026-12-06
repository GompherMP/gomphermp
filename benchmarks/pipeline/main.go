package main

import (
	"fmt"
	"math"
	"os"
	goruntime "runtime"
	"time"
)

const (
	ChunkCount = 4
	ChunkSize  = 1 << 20
)

func numProcs() int { return goruntime.GOMAXPROCS(0) }

func stage1(input []float64, output []float64) {
	for i, v := range input {
		output[i] = math.Sqrt(v)
	}
}

func stage2(data []float64) float64 {
	s := 0.0
	for _, v := range data {
		s += math.Log1p(v)
	}
	return s
}

func pipelineSeq(chunks [][]float64, bufs [][]float64) float64 {
	total := 0.0
	for i := range chunks {
		stage1(chunks[i], bufs[i])
		total += stage2(bufs[i])
	}
	return total
}

func pipelineManual(chunks [][]float64, bufs [][]float64) float64 {
	p := numProcs()
	results := make([]float64, ChunkCount)
	ch := make(chan int, ChunkCount)
	for i := range chunks {
		ch <- i
	}
	close(ch)
	done := make(chan struct{}, p)
	for w := 0; w < p; w++ {
		go func() {
			for i := range ch {
				stage1(chunks[i], bufs[i])
				results[i] = stage2(bufs[i])
			}
			done <- struct{}{}
		}()
	}
	for w := 0; w < p; w++ {
		<-done
	}
	total := 0.0
	for _, v := range results {
		total += v
	}
	return total
}

func pipelineGompher(chunks [][]float64, bufs [][]float64) float64 {
	partials := make([]float64, ChunkCount)
	var total float64

	//gompher taskgroup
	{
		for i := 0; i < ChunkCount; i++ {
			//gompher task firstprivate(i) depend(out:bufs[i])
			{
				stage1(chunks[i], bufs[i])
			}
		}
		for i := 0; i < ChunkCount; i++ {
			//gompher task firstprivate(i) depend(in:bufs[i], out:partials[i])
			{
				partials[i] = stage2(bufs[i])
			}
		}
		//gompher task depend(in:partials[0], partials[1], partials[2], partials[3], out:total)
		{
			total = partials[0] + partials[1] + partials[2] + partials[3]
		}
	}
	return total
}

func durMean(ts []time.Duration) time.Duration {
	var sum int64
	for _, t := range ts {
		sum += int64(t)
	}
	return time.Duration(sum / int64(len(ts)))
}

func durStd(ts []time.Duration, m time.Duration) time.Duration {
	var v float64
	for _, t := range ts {
		d := float64(int64(t) - int64(m))
		v += d * d
	}
	return time.Duration(math.Sqrt(v / float64(len(ts))))
}

func printCSV(name, variant string, times []time.Duration) {
	p := numProcs()
	for i, t := range times {
		fmt.Printf("%s,%d,%s,%d,%d\n", name, p, variant, i+1, int64(t))
	}
}

func main() {
	chunks := make([][]float64, ChunkCount)
	bufs := make([][]float64, ChunkCount)
	for i := range chunks {
		chunks[i] = make([]float64, ChunkSize)
		bufs[i] = make([]float64, ChunkSize)
		for j := range chunks[i] {
			chunks[i][j] = float64(j+1) + float64(i)*0.01
		}
	}
	const runs = 10
	timesSeq := make([]time.Duration, runs)
	timesMan := make([]time.Duration, runs)
	timesGmp := make([]time.Duration, runs)

	var rs, rm, rg float64
	for r := 0; r < runs; r++ {
		t0 := time.Now()
		rs = pipelineSeq(chunks, bufs)
		timesSeq[r] = time.Since(t0)
	}
	for r := 0; r < runs; r++ {
		t0 := time.Now()
		rm = pipelineManual(chunks, bufs)
		timesMan[r] = time.Since(t0)
	}
	for r := 0; r < runs; r++ {
		t0 := time.Now()
		rg = pipelineGompher(chunks, bufs)
		timesGmp[r] = time.Since(t0)
	}

	printCSV("pipeline", "seq", timesSeq)
	printCSV("pipeline", "manual", timesMan)
	printCSV("pipeline", "gompher", timesGmp)

	eps := math.Abs(rs) * 1e-9
	tSeq, tSeqStd := durMean(timesSeq), durStd(timesSeq, durMean(timesSeq))
	tMan, tManStd := durMean(timesMan), durStd(timesMan, durMean(timesMan))
	tGmp, tGmpStd := durMean(timesGmp), durStd(timesGmp, durMean(timesGmp))

	fmt.Fprintf(os.Stderr, "Pipeline\tseq=%v±%v\tmanual=%v±%v\tgompher=%v±%v\tspeedup_manual=%.2fx\tspeedup_gompher=%.2fx\tgmp_vs_manual=%.2fx\tcorrect=%v/%v\n",
		tSeq, tSeqStd, tMan, tManStd, tGmp, tGmpStd,
		float64(tSeq)/float64(tMan), float64(tSeq)/float64(tGmp), float64(tMan)/float64(tGmp),
		math.Abs(rm-rs) < eps, math.Abs(rg-rs) < eps)
}
