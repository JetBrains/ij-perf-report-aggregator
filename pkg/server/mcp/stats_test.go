package mcp

import (
	"math"
	"slices"
	"testing"
)

// noisy returns n deterministic integer values scattered uniformly within level ± spread, the shape
// of a perf metric without a trend. The same seed always gives the same series.
func noisy(seed uint32, n int, level, spread float64) []float64 {
	out := make([]float64, n)
	state := seed
	for i := range out {
		state = state*1664525 + 1013904223
		out[i] = math.Round(level + (float64((state>>8)%2001)/1000-1)*spread)
	}
	return out
}

func TestDescribe_KnownSeries(t *testing.T) {
	t.Parallel()
	d := describe([]float64{10, 12, 11, 100, 9})
	if d.n != 5 || d.median != 11 || d.min != 9 || d.max != 100 {
		t.Errorf("describe = %+v", d)
	}
	// Deviations from 11 are 1, 1, 0, 89, 2: the outlier does not move their median.
	if d.mad != 1 {
		t.Errorf("mad = %v, want 1", d.mad)
	}
	// The differences of the ten pairs are 1, 1, 1, 2, 2, 3, 88, 89, 90, 91: their median is 2.5.
	if got, want := d.sigma(), shamosScale*2.5; math.Abs(got-want) > 1e-9 {
		t.Errorf("sigma = %v, want %v", got, want)
	}
	if got, want := d.robustZ(100), 89/(shamosScale*2.5); math.Abs(got-want) > 1e-9 {
		t.Errorf("robustZ(100) = %v, want %v", got, want)
	}
}

// A timer in whole milliseconds: most builds tie, so the deviation of half of them from the median
// is 0 while the builds do differ by a millisecond or two.
func TestDistribution_SigmaOfTiedValuesIsAboutTheMeasurementStep(t *testing.T) {
	t.Parallel()
	values := slices.Concat(slices.Repeat([]float64{22}, 16), slices.Repeat([]float64{23}, 6), slices.Repeat([]float64{21}, 4), []float64{24, 24, 25, 25})
	d := describe(values)
	if d.mad != 0 {
		t.Fatalf("the fixture must have a MAD of 0, got %v", d.mad)
	}
	if got := d.sigma(); got < 1 || got > 1.1 {
		t.Errorf("sigma = %v, want about one millisecond", got)
	}
	// One millisecond above the median is an ordinary build, not forty noise units away.
	if z := d.robustZ(23); z < 0.9 || z > 1 {
		t.Errorf("robustZ(23) = %v", z)
	}
}

func TestDistribution_SigmaIsNeverBelowTheMeasurementStep(t *testing.T) {
	t.Parallel()
	// More than 70% of the builds tie: half of the pairs differ by 0, and so does the Shamos spread.
	ties := describe(slices.Concat(slices.Repeat([]float64{22}, 27), []float64{23, 23, 24}))
	if got := ties.sigma(); got != 1 {
		t.Errorf("sigma of integer ties = %v, want the step 1", got)
	}
	// The step comes from the values, not from an assumption that they are whole numbers.
	hundredths := describe(slices.Concat(slices.Repeat([]float64{4.37}, 27), []float64{4.38, 4.39, 4.39}))
	if got := hundredths.sigma(); math.Abs(got-0.01) > 1e-9 {
		t.Errorf("sigma of ties in hundredths = %v, want the step 0.01", got)
	}
}

func TestDistribution_Percentile(t *testing.T) {
	t.Parallel()
	d := describe([]float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10})
	cases := map[float64]float64{0: 0, 1: 5, 5.5: 50, 10: 95, 11: 100}
	for value, want := range cases {
		if got := d.percentile(value); got != want {
			t.Errorf("percentile(%v) = %v, want %v", value, got, want)
		}
	}
}

func TestDistribution_SigmaOfConstantSeriesIsNotZero(t *testing.T) {
	t.Parallel()
	d := describe([]float64{500, 500, 500, 500, 500})
	if d.sigma() <= 0 {
		t.Fatalf("sigma must stay positive, got %v", d.sigma())
	}
	// A change of a constant series is as unusual as it gets, and still a finite number.
	if z := d.robustZ(600); z != maxZ {
		t.Errorf("robustZ = %v, want the cap %v", z, maxZ)
	}
}

func TestSeparation(t *testing.T) {
	t.Parallel()
	low, high := []float64{1, 2, 3}, []float64{4, 5, 6}
	if got := separation(low, high); got != 1 {
		t.Errorf("fully separated upwards = %v, want 1", got)
	}
	if got := separation(high, low); got != 0 {
		t.Errorf("fully separated downwards = %v, want 0", got)
	}
	if got := separation(low, low); got != 0.5 {
		t.Errorf("identical sides = %v, want 0.5", got)
	}
}

func TestCompareSides_ClearStep(t *testing.T) {
	t.Parallel()
	c := compareSides(noisy(1, 30, 1800, 40), noisy(2, 30, 2050, 40))
	if c.strength != shiftClear {
		t.Fatalf("a +250 step over ±40 noise must be clear: %+v", c)
	}
	if c.sep != 1 || c.shift < 200 || c.shiftPct() < 10 || c.shiftZ() < 5 {
		t.Errorf("sep=%v shift=%v pct=%v z=%v", c.sep, c.shift, c.shiftPct(), c.shiftZ())
	}
}

// A counter that takes two values: the median jumps from one to the other when a few builds change
// sides, while the typical difference between two builds stays 0.
func TestCompareSides_ShiftOfTwoLevelSeriesIsNotTheDifferenceOfMedians(t *testing.T) {
	t.Parallel()
	before := slices.Concat(slices.Repeat([]float64{1000}, 16), slices.Repeat([]float64{1122}, 14))
	after := slices.Concat(slices.Repeat([]float64{1000}, 14), slices.Repeat([]float64{1122}, 16))
	c := compareSides(before, after)
	if c.before.median != 1000 || c.after.median != 1122 {
		t.Fatalf("the medians of the fixture must differ by 12%%: %v → %v", c.before.median, c.after.median)
	}
	if c.shift != 0 || c.shiftPct() != 0 {
		t.Errorf("shift = %v (%v%%), want 0: two more builds at the upper value are no level shift", c.shift, c.shiftPct())
	}
	if c.strength != shiftNone {
		t.Errorf("strength = %v, want none", c.strength)
	}
}

func TestCompareSides_ShiftAgreesWithTheRanks(t *testing.T) {
	t.Parallel()
	// Whole milliseconds: both medians are 22, and yet every second after build is one lower.
	before := slices.Concat(slices.Repeat([]float64{22}, 20), slices.Repeat([]float64{23}, 10))
	after := slices.Concat(slices.Repeat([]float64{21}, 14), slices.Repeat([]float64{22}, 16))
	c := compareSides(before, after)
	if c.before.median != 22 || c.after.median != 22 {
		t.Fatalf("the medians of the fixture must be equal: %v → %v", c.before.median, c.after.median)
	}
	if c.sep >= 0.5 || c.shift >= 0 {
		t.Errorf("sep = %v, shift = %v: the shift must be downwards, as the pairs are", c.sep, c.shift)
	}
}

func TestSideComparison_Small(t *testing.T) {
	t.Parallel()
	// 2090 → 2106 MB over ±3 MB of noise: every after build is above every before build, by 0.8%.
	c := compareSides(noisy(11, 30, 2090, 3), noisy(12, 30, 2106, 3))
	if c.strength != shiftClear || !c.small() {
		t.Errorf("a clear +0.8%% step must be flagged small: strength %v, shift %v%%", c.strength, c.shiftPct())
	}
	if big := compareSides(noisy(1, 30, 1800, 40), noisy(2, 30, 2050, 40)); big.small() {
		t.Errorf("a +14%% step is not small")
	}
	if flat := compareSides(noisy(1, 30, 1800, 40), noisy(3, 30, 1800, 40)); flat.small() {
		t.Errorf("no shift is not a small shift")
	}
}

func TestCompareSides_PureNoise(t *testing.T) {
	t.Parallel()
	for seed := uint32(1); seed <= 40; seed++ {
		c := compareSides(noisy(seed, 30, 1800, 40), noisy(seed+1000, 30, 1800, 40))
		if c.strength == shiftClear {
			t.Errorf("seed %d: two samples of one distribution judged a clear step: sep=%v z=%v", seed, c.sep, c.z)
		}
	}
}

func TestCompareSides_SmallStepIsOnlyPossible(t *testing.T) {
	t.Parallel()
	// A shift of less than half of the noise amplitude: visible in the ranks, not separated.
	c := compareSides(noisy(3, 30, 1800, 60), noisy(4, 30, 1825, 60))
	if c.strength != shiftPossible {
		t.Errorf("strength = %v (sep=%v z=%v), want possible", c.strength, c.sep, c.z)
	}
}

func TestCompareSides_FewBuildsAreNeverAStep(t *testing.T) {
	t.Parallel()
	// Two builds far above everything before: suggestive, and no basis for a level.
	c := compareSides(noisy(5, 30, 1800, 40), []float64{2050, 2060})
	if c.strength != shiftNone {
		t.Errorf("two after builds must not make a step, got strength %v", c.strength)
	}
	if reverse := compareSides([]float64{1800, 1810}, noisy(6, 30, 2050, 40)); reverse.strength != shiftNone {
		t.Errorf("two before builds must not make a baseline, got strength %v", reverse.strength)
	}
}

func TestStrongestChangePoint_SitsExactlyAtTheStep(t *testing.T) {
	t.Parallel()
	for _, at := range []int{5, 20, 30, 41, 55} {
		series := slices.Concat(noisy(7, at, 1800, 40), noisy(8, 60-at, 2000, 40))
		index, c, ok := strongestChangePoint(series)
		if !ok || index != at {
			t.Errorf("step at %d found at %d (clear=%v)", at, index, ok)
		}
		if c.before.n != at || c.after.n != 60-at {
			t.Errorf("step at %d: sides %d/%d", at, c.before.n, c.after.n)
		}
	}
}

func TestStrongestChangePoint_NoneInNoise(t *testing.T) {
	t.Parallel()
	for seed := uint32(1); seed <= 40; seed++ {
		if index, _, ok := strongestChangePoint(noisy(seed, 60, 1800, 40)); ok {
			t.Errorf("seed %d: noise has a clear change point at %d", seed, index)
		}
	}
}

func TestStrongestChangePoint_TooShortToSplit(t *testing.T) {
	t.Parallel()
	if _, _, ok := strongestChangePoint([]float64{1, 2, 300, 400, 500}); ok {
		t.Error("five builds cannot be split into two sides of three")
	}
}

func TestCountBeyond(t *testing.T) {
	t.Parallel()
	baseline := describe(noisy(9, 30, 1000, 20))
	values := []float64{1000, 1010, 1500, 1600, 400}
	if got := countBeyond(values, baseline, 1); got != 2 {
		t.Errorf("spikes above = %d, want 2", got)
	}
	if got := countBeyond(values, baseline, -1); got != 1 {
		t.Errorf("spikes below = %d, want 1", got)
	}
}

// A timer with a heavy upper tail: one build in eight is far above the others. Three noise units
// above the median are passed by ordinary builds all the time; the range of the baseline is not.
func TestCountBeyond_HeavyTailIsNotASpikeEveryEighthBuild(t *testing.T) {
	t.Parallel()
	values := make([]float64, 0, 40)
	for i := range 40 {
		v := 100 + float64(i%5)
		if i%8 == 7 {
			v = 130 + float64(i%3)
		}
		values = append(values, v)
	}
	baseline := describe(values)
	if limit := baseline.median + spikeThreshold*baseline.sigma(); limit >= 130 {
		t.Fatalf("the fixture must put its tail beyond 3 noise units, limit %v", limit)
	}
	if got := countBeyond(values, baseline, 1); got > 1 {
		t.Errorf("%d of 40 baseline builds are spikes of their own baseline, want at most 1", got)
	}
	if got := countBeyond([]float64{131, 150, 104}, baseline, 1); got != 1 {
		t.Errorf("spikes = %d, want only the build above the range of the baseline", got)
	}
}

func TestPulseLength(t *testing.T) {
	t.Parallel()
	baseline := describe(noisy(21, 30, 1000, 20))
	high, low := noisy(22, 30, 1300, 20), noisy(23, 30, 1000, 5)
	cases := []struct {
		name      string
		after     []float64
		run       int
		confirmed bool
	}{
		{"10 builds away, 20 back", slices.Concat(high[:10], low[:20]), 10, true},
		{"6 builds away, 5 back", slices.Concat(high[:6], low[:5]), 6, true},
		// The production case: 27 builds at a new level, 3 lower ones at the end of the window.
		{"27 builds away, 3 back", slices.Concat(high[:27], low[:3]), 27, false},
		{"10 builds away, 4 back", slices.Concat(high[:10], low[:4]), 10, false},
		{"20 builds away, 9 back", slices.Concat(high[:20], low[:9]), 20, false},
		{"never back", high, 0, false},
		{"never away", low, 0, false},
		{"2 builds back are no return at all", slices.Concat(high[:10], low[:2]), 0, false},
	}
	for _, c := range cases {
		if run, confirmed := pulseLength(c.after, baseline, 1); run != c.run || confirmed != c.confirmed {
			t.Errorf("%s: run %d confirmed %v, want %d %v", c.name, run, confirmed, c.run, c.confirmed)
		}
	}
}

func TestRoundStat(t *testing.T) {
	t.Parallel()
	cases := map[float64]float64{1812.5: 1812.5, 1812.4567: 1812.5, 28.1694: 28.17, 0.123456: 0.1235, math.NaN(): 0}
	for in, want := range cases {
		if got := roundStat(in); got != want {
			t.Errorf("roundStat(%v) = %v, want %v", in, got, want)
		}
	}
}
