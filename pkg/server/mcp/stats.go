package mcp

import (
	"math"
	"slices"

	"github.com/AndreyAkinshin/pragmastat/go/v4"
)

// The statistics of the step check. They are chosen to be explainable in one sentence each and to
// survive what perf series are made of: outliers, skew, ties, and few builds. Hence medians, ranks and
// pairwise differences, no means and no normality.

// shamosScale turns the median absolute difference between two builds (the Shamos estimator,
// Pragmastat's Spread) into the standard deviation of a normal distribution with the same spread,
// which makes a robust z-score read like an ordinary one.
const shamosScale = 1.048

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
	noise      float64 // see sigma; 0 when the values are all equal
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
	// Spread fails on an empty sample only.
	spread, _ := pragmastat.Spread(d.sortedVals)
	d.noise = math.Max(shamosScale*spread, valueStep(d.sortedVals))
	return d
}

// valueStep is the resolution the values were measured with, as far as they show it: the smallest
// gap between two distinct values. 0 when all values are equal.
func valueStep(sorted []float64) float64 {
	step := 0.0
	for i := 1; i < len(sorted); i++ {
		if gap := sorted[i] - sorted[i-1]; gap > 0 && (step == 0 || gap < step) {
			step = gap
		}
	}
	return step
}

// sigma is the noise unit: the robust estimate of the typical deviation of one build from the
// median. It is the scaled Shamos spread and not the scaled MAD, because perf values are often whole
// milliseconds or counts: when most builds tie, MAD is 0 while the builds still differ. For the same
// reason it is never below the measurement step, so a build one step from the median is about one
// unit away from it, not forty. A constant series shows no step; a thousandth of the level then
// keeps a division by the unit meaningful.
func (d distribution) sigma() float64 {
	if d.noise > 0 {
		return d.noise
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

// smallShiftPct is the size under which a shift is flagged as small. Ranks see a shift of any size
// once the noise is low enough, and whether half a percent matters depends on the metric: the flag
// keeps a statistically clear step from reading as a regression by itself.
const smallShiftPct = 1.0

// sideComparison is the two sides of a split and how far apart they are.
type sideComparison struct {
	before, after distribution
	shift         float64 // see shiftBetween
	sep           float64
	z             float64 // rankZ of sep
	strength      shiftStrength
}

// shiftBetween is the Hodges-Lehmann estimate of the shift from before to after: the median of the
// differences (after build − before build) over all pairs. Unlike the difference of the two medians
// it agrees with the rank statistics by construction, and it does not jump when a discrete or bimodal
// series moves a few builds from one of its values to another. 0 when a side is empty.
func shiftBetween(before, after []float64) float64 {
	shift, err := pragmastat.Shift(after, before)
	if err != nil {
		return 0
	}
	return shift
}

func compareSides(before, after []float64) sideComparison {
	c := sideComparison{before: describe(before), after: describe(after)}
	c.shift = shiftBetween(before, after)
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

// small is true for a shift that the ranks see and that is under smallShiftPct of the level. A level
// of 0 has no percentage, so nothing is small there.
func (c sideComparison) small() bool {
	return c.strength != shiftNone && c.before.median != 0 && math.Abs(c.shiftPct()) < smallShiftPct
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

// A spike is a build outside the usual range of the baseline on one side: more than spikeThreshold
// noise units from its median, and beyond the spikeTail quantile of its own builds. The first rule
// alone would hold for one build in a few hundred if the noise were normal; perf timings have heavy
// tails, and 3 to 8% of ordinary builds lie that far out. The second rule bounds the rate by the
// baseline itself: about one ordinary build in forty, whatever the shape of the noise.
const (
	spikeThreshold = 3.0
	spikeTail      = 0.025
)

// spikeLimit is the value beyond which a build is a spike on the side given by direction (+1 above,
// -1 below).
func (d distribution) spikeLimit(direction float64) float64 {
	if direction > 0 {
		return math.Max(d.median+spikeThreshold*d.sigma(), quantileOf(d.sortedVals, 1-spikeTail))
	}
	return math.Min(d.median-spikeThreshold*d.sigma(), quantileOf(d.sortedVals, spikeTail))
}

// countBeyond counts the spikes among the values, on the side given by direction.
func countBeyond(values []float64, baseline distribution, direction float64) int {
	limit := baseline.spikeLimit(direction)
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
