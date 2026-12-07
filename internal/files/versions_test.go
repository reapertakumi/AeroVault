package files

import (
	"slices"
	"strconv"
	"testing"
	"time"
)

func mkVersions(now time.Time, ages ...time.Duration) []Version {
	var out []Version
	for i, a := range ages { // newest first
		out = append(out, Version{ID: strconv.Itoa(i), CreatedAt: now.Add(-a).Unix()})
	}
	return out
}

func TestExpiredSimpleAndTrashcan(t *testing.T) {
	now := time.Now()
	list := mkVersions(now, time.Minute, time.Hour, 48*time.Hour, 40*24*time.Hour)
	got := expired(list, Retention{Mode: ModeSimple, Keep: 2, Days: 0}, now)
	if !slices.Equal(got, []string{"2", "3"}) {
		t.Fatalf("simple keep 2: %v", got)
	}
	got = expired(list, Retention{Mode: ModeSimple, Keep: 10, Days: 30}, now)
	if !slices.Equal(got, []string{"3"}) {
		t.Fatalf("simple 30 days: %v", got)
	}
	got = expired(list, Retention{Mode: ModeTrashcan, Keep: 5, Days: 1}, now)
	if !slices.Equal(got, []string{"1", "2", "3"}) {
		t.Fatalf("trash can: %v", got)
	}
	if got := expired(list, Retention{Mode: ModeOff, Keep: 1, Days: 1}, now); len(got) != 0 {
		t.Fatalf("off removed %v", got)
	}
}

func TestExpiredStaggered(t *testing.T) {
	now := time.Now()
	s := func(n int) time.Duration { return time.Duration(n) * time.Second }
	list := mkVersions(now,
		s(10), s(20), s(70), // within the first hour: one per 30 s -> 20 s is too close to 10 s
		2*time.Hour, 2*time.Hour+10*time.Minute, // first day: one per hour -> the second goes
		5*24*time.Hour, 5*24*time.Hour+time.Hour, // first month: one per day -> the second goes
		400*24*time.Hour, // older than max age
	)
	got := expired(list, Retention{Mode: ModeStaggered, Keep: 1, Days: 365}, now)
	if !slices.Equal(got, []string{"1", "4", "6", "7"}) {
		t.Fatalf("staggered: %v", got)
	}
}
