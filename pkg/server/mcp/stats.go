package mcp

import (
	"math"
	"slices"
)

// The statistics of the step check. They are chosen to be explainable in one sentence each and to
// survive what perf series are made of: outliers, skew, and few builds. Hence medians and ranks, no
// means and no normality.

// madScale turns a median absolute deviation into the standard deviation of a normal distribution
// with the same spread, which makes a robust z-score read like an ordinary one.
const madScale = 1.4826

func sortedCopy(values []float64) []float64 {
	out := slices.Clone(values)
	slices.Sort(out)
	return out
}

// quantileOf returns the q-quantile of sorted values, interpolating between neighbours.
func quantileOf(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	pos := q * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := min(lo+1, len(sorted)-1)
	return sorted[lo] + (sorted[hi]-sorted[lo])*(pos-float64(lo))
}

func medianOf(values []float64) float64 {
	return quantileOf(sortedCopy(values), 0.5)
}

// distribution summarises the values of one side of a split.
type distribution struct {
	n          int
	median     float64
	mad        float64 // median absolute deviation from the median
	min, max   float64
	q1, q3     float64
	sortedVals []float64
}

func describe(values []float64) distribution {
	d := distribution{n: len(values)}
	if d.n == 0 {
		return d
	}
	d.sortedVals = sortedCopy(values)
	d.median = quantileOf(d.sortedVals, 0.5)
	d.q1, d.q3 = quantileOf(d.sortedVals, 0.25), quantileOf(d.sortedVals, 0.75)
	d.min, d.max = d.sortedVals[0], d.sortedVals[d.n-1]
	deviations := make([]float64, d.n)
	for i, v := range d.sortedVals {
		deviations[i] = math.Abs(v - d.median)
	}
	d.mad = medianOf(deviations)
	return d
}

// sigma is the robust estimate of the typical deviation of one build from the median: the scaled
// MAD, the scaled interquartile range when more than half of the builds are identical, and a
// thousandth of the level when the series is constant, so that a division by it stays meaningful.
func (d distribution) sigma() float64 {
	if s := madScale * d.mad; s > 0 {
		return s
	}
	if s := (d.q3 - d.q1) / 1.349; s > 0 {
		return s
	}
	return math.Max(math.Abs(d.median)/1000, 1e-9)
}

// maxZ caps z-scores: beyond it the number says nothing more, and a constant baseline would
// otherwise print astronomic values.
const maxZ = 99

// robustZ is how many typical deviations a value lies from the median of the distribution.
func (d distribution) robustZ(value float64) float64 {
	return math.Max(-maxZ, math.Min(maxZ, (value-d.median)/d.sigma()))
}

// percentile is the share of the distribution at or below the value, in percent: 100 means above
// every build, 0 below every build, 50 the median. Equal values count half.
func (d distribution) percentile(value float64) float64 {
	if d.n == 0 {
		return 0
	}
	below, equal := 0, 0
	for _, v := range d.sortedVals {
		switch {
		case v < value:
			below++
		case v == value:
			equal++
		}
	}
	return 100 * (float64(below) + float64(equal)/2) / float64(d.n)
}

// separation is the share of (before build, after build) pairs in which the after build is higher,
// equal values counting half: 0.5 means the two sides are indistinguishable, 1 that every after
// build is above every before build, 0 that every one is below. It is the Mann-Whitney statistic
// divided by the number of pairs, and it does not care about outliers or the shape of the noise.
func separation(before, after []float64) float64 {
	if len(before) == 0 || len(after) == 0 {
		return 0.5
	}
	wins := 0.0
	for _, a := range after {
		for _, b := range before {
			switch {
			case a > b:
				wins++
			case a == b:
				wins += 0.5
			}
		}
	}
	return wins / float64(len(before)*len(after))
}

// rankZ is the z-score of a separation under the hypothesis that both sides come from one
// distribution (the normal approximation of the rank-sum test). It is what keeps a clean-looking
// separation of very few builds from being called a step.
func rankZ(sep float64, n1, n2 int) float64 {
	if n1 == 0 || n2 == 0 {
		return 0
	}
	return (sep - 0.5) * math.Sqrt(12*float64(n1)*float64(n2)/float64(n1+n2+1))
}

// Thresholds of the verdicts. A step is "clear" when an after build beats a before build in at least
// 80% of the pairs (or loses in 80%) and that is at least 3 standard errors away from chance; it is
// "possible" from 65% and 2 standard errors. For normal noise 80% corresponds to a shift of about 1.2
// typical deviations of a build, 65% to about half of one.
const (
	clearSeparation    = 0.80
	clearRankZ         = 3.0
	possibleSeparation = 0.65
	possibleRankZ      = 2.0

	// A change point is the best of many candidate splits, so chance alone finds a "clear" one in
	// about 1 of 80 windows of pure noise at 3 standard errors; at 3.5 it is 1 of 300.
	changePointRankZ = 3.5

	minBeforeBuilds = 5 // fewer builds than this are no baseline
	minAfterBuilds  = 3 // fewer builds than this cannot show a level
)

type shiftStrength int

const (
	shiftNone shiftStrength = iota
	shiftPossible
	shiftClear
)

// sideComparison is the two sides of a split and how far apart they are.
type sideComparison struct {
	before, after distribution
	shift         float64 // after median - before median
	sep           float64
	z             float64 // rankZ of sep
	strength      shiftStrength
}

func compareSides(before, after []float64) sideComparison {
	c := sideComparison{before: describe(before), after: describe(after)}
	c.shift = c.after.median - c.before.median
	c.sep = separation(before, after)
	c.z = rankZ(c.sep, len(before), len(after))
	distance, z := math.Abs(c.sep-0.5)+0.5, math.Abs(c.z)
	switch {
	case len(before) < minBeforeBuilds || len(after) < minAfterBuilds:
		c.strength = shiftNone
	case distance >= clearSeparation && z >= clearRankZ:
		c.strength = shiftClear
	case distance >= possibleSeparation && z >= possibleRankZ:
		c.strength = shiftPossible
	}
	return c
}

// shiftPct is the shift relative to the before median, in percent; 0 when that median is 0.
func (c sideComparison) shiftPct() float64 {
	if c.before.median == 0 {
		return 0
	}
	return 100 * c.shift / math.Abs(c.before.median)
}

// shiftZ is the shift in units of the typical deviation of one before build.
func (c sideComparison) shiftZ() float64 {
	return math.Max(-maxZ, math.Min(maxZ, c.shift/c.before.sigma()))
}

// minSegment is the fewest builds a side of a change point may hold.
const minSegment = 3

// strongestChangePoint finds the split of a series into an earlier and a later part that makes both
// parts most homogeneous: the one with the smallest total distance of the builds from the median of
// their own part. A build put on the wrong side of a real step adds the whole step to that distance,
// so the minimum sits exactly at the step, which a comparison of the two medians alone would not
// guarantee (a median does not notice a few misplaced builds). It returns the index of the first
// build of the later part and the comparison of the two parts. The bool is false when the series is
// too short to split or when the best split is not a clear step by the thresholds above.
func strongestChangePoint(values []float64) (int, sideComparison, bool) {
	index, best := 0, math.Inf(1)
	for i := minSegment; i <= len(values)-minSegment; i++ {
		cost := 0.0
		for _, part := range [][]float64{values[:i], values[i:]} {
			median := medianOf(part)
			for _, v := range part {
				cost += math.Abs(v - median)
			}
		}
		if cost < best {
			best, index = cost, i
		}
	}
	if math.IsInf(best, 1) {
		return 0, sideComparison{}, false
	}
	c := compareSides(values[:index], values[index:])
	return index, c, c.strength == shiftClear && math.Abs(c.z) >= changePointRankZ
}

// nearerShare is the share of the values that lie nearer to one level than to another.
func nearerShare(values []float64, level, other float64) float64 {
	if len(values) == 0 {
		return 0
	}
	nearer := 0
	for _, v := range values {
		if math.Abs(v-level) < math.Abs(v-other) {
			nearer++
		}
	}
	return float64(nearer) / float64(len(values))
}

// spikeThreshold is how many typical deviations above (or below) the before median a build must be
// to count as a spike: far enough that ordinary noise produces one in a few hundred builds.
const spikeThreshold = 3.0

// countBeyond counts the values further than `threshold` typical deviations from the median of the
// baseline, on the side given by direction (+1 above, -1 below).
func countBeyond(values []float64, baseline distribution, direction float64) int {
	limit := baseline.median + direction*spikeThreshold*baseline.sigma()
	n := 0
	for _, v := range values {
		if (direction > 0 && v > limit) || (direction < 0 && v < limit) {
			n++
		}
	}
	return n
}

// roundTo keeps the digits that carry information: values print as measured, statistics with a few
// decimals instead of fifteen.
func roundTo(v float64, decimals int) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	scale := math.Pow(10, float64(decimals))
	return math.Round(v*scale) / scale
}

// roundStat rounds a statistic of measurements to at most three significant decimals: whole numbers
// for values in the hundreds and above, more for small ones.
func roundStat(v float64) float64 {
	switch a := math.Abs(v); {
	case a >= 100:
		return roundTo(v, 1)
	case a >= 1:
		return roundTo(v, 2)
	default:
		return roundTo(v, 4)
	}
}
