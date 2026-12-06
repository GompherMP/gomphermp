package main

// Sample is one row of the synthetic workload used by main.go. Keeping it in a
// sibling file proves that directives resolve named types across the package.
type Sample struct {
	ID    int
	Value int
	Group int
}

// Summary is the aggregate computed both sequentially and in parallel.
type Summary struct {
	Count int
	Sum   int
	Min   int
	Max   int
	Mean  float64
}

// NewSamples builds a deterministic data set with an uneven distribution.
func NewSamples(n int) []Sample {
	samples := make([]Sample, n)
	for i := range samples {
		samples[i] = Sample{
			ID:    i,
			Value: (i*29 + i*i*17) % 10007,
			Group: i % 8,
		}
	}
	return samples
}

// Summarize packages the reduced scalars into a Summary.
func Summarize(samples []Sample, sum, minVal, maxVal int) Summary {
	count := len(samples)
	mean := 0.0
	if count > 0 {
		mean = float64(sum) / float64(count)
	}
	return Summary{Count: count, Sum: sum, Min: minVal, Max: maxVal, Mean: mean}
}

// SequentialSummary is the reference implementation for verification.
func SequentialSummary(samples []Sample) Summary {
	sum := 0
	minVal := samples[0].Value
	maxVal := samples[0].Value
	for _, s := range samples {
		sum += s.Value
		if s.Value < minVal {
			minVal = s.Value
		}
		if s.Value > maxVal {
			maxVal = s.Value
		}
	}
	return Summarize(samples, sum, minVal, maxVal)
}

// Equal compares every field of two summaries.
func (s Summary) Equal(other Summary) bool {
	return s.Count == other.Count &&
		s.Sum == other.Sum &&
		s.Min == other.Min &&
		s.Max == other.Max &&
		s.Mean == other.Mean
}
