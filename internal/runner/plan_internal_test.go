package runner

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

// bruteForce returns the highest total value of a set of the items that fits in free, trying every set.
func bruteForce(items []item, free budget) float64 {
	best := 0.0
	for set := range 1 << len(items) {
		var used budget
		value := 0.0
		for i, it := range items {
			if set&(1<<i) != 0 {
				used.cpus += it.need.cpus
				used.memory += it.need.memory
				value += it.value
			}
		}
		if used.cpus <= free.cpus && used.memory <= free.memory {
			best = max(best, value)
		}
	}
	return best
}

func TestThePlanIsTheSetOfJobsOfTheHighestValueThatFits(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	names := []ClassName{"xsmall", "xsmall-hm", "small", "small-hm", "medium", "large", "xlarge"}
	now := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	for round := range 300 {
		capacity := Capacity{CPUs: 6 + random.IntN(4), MemoryGiB: 12 + random.IntN(8)}
		a, err := NewAllocator(AllocatorConfig{Capacity: capacity, Classes: names, Now: func() time.Time { return now }})
		if err != nil {
			t.Fatal(err)
		}
		jobs := 0
		for _, name := range names {
			for range random.IntN(3) {
				if jobs == 12 {
					break
				}
				a.waiting[name] = append(a.waiting[name], now.Add(-time.Duration(random.IntN(600))*time.Second))
				jobs++
			}
			slices.SortFunc(a.waiting[name], time.Time.Compare)
		}
		free := budget{cpus: capacity.CPUs, memory: capacity.MemoryGiB}
		counts := a.plan(now, free, "xsmall")
		var items []item
		var used budget
		got := 0.0
		for _, name := range a.order {
			need := units(a.classes[name])
			stamps := a.waiting[name]
			if name == "xsmall" && len(stamps) == 0 {
				stamps = []time.Time{now}
			}
			share := float64(need.cpus)/float64(capacity.CPUs) + float64(need.memory)/float64(capacity.MemoryGiB)
			for i, since := range stamps {
				value := share * (1 + float64(now.Sub(since))/float64(valueWait))
				items = append(items, item{class: name, need: need, value: value})
				if i < counts[name] {
					got += value
				}
			}
			if counts[name] > len(stamps) {
				t.Fatalf("round %d: the plan starts %d jobs of %s, more than the %d waiting", round, counts[name], name, len(stamps))
			}
			used.cpus += counts[name] * need.cpus
			used.memory += counts[name] * need.memory
		}
		if used.cpus > free.cpus || used.memory > free.memory {
			t.Fatalf("round %d: the plan %v takes %+v, more than %+v", round, counts, used, free)
		}
		if want := bruteForce(items, free); math.Abs(got-want) > 1e-9 {
			t.Fatalf("round %d: the plan %v is worth %v, want %v", round, counts, got, want)
		}
	}
}
