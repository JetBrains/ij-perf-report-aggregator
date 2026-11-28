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
	if got := d.sigma(); math.Abs(got-madScale) > 1e-9 {
		t.Errorf("sigma = %v, want %v", got, madScale)
	}
	if got := d.robustZ(100); got != 89/madScale {
		t.Errorf("robustZ(100) = %v", got)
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

func TestRoundStat(t *testing.T) {
	t.Parallel()
	cases := map[float64]float64{1812.5: 1812.5, 1812.4567: 1812.5, 28.1694: 28.17, 0.123456: 0.1235, math.NaN(): 0}
	for in, want := range cases {
		if got := roundStat(in); got != want {
			t.Errorf("roundStat(%v) = %v, want %v", in, got, want)
		}
	}
}
