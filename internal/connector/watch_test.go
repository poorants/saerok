package connector

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestWatch(t *testing.T) {
	at := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	var told []string
	w := &Watch{hourly: 100, now: func() time.Time { return at }, tell: func(s string) { told = append(told, s) }}
	want := func(step string, err error, over bool, news ...string) {
		t.Helper()
		if errors.Is(err, errLimit) != over || !slices.Equal(told, news) {
			t.Errorf("%s: %v %q", step, err, told)
		}
		told = nil
	}
	const in, limit = "Saerok connector: me came in and is reading", "Saerok connector: me reached the reading limit; reading is paused"
	want("first", w.use("me", 60), false, in)
	want("to the limit", w.use("me", 40), false)
	want("over", w.use("me", 1), true, limit)
	want("someone else has no more", w.use("you", 1), true, "Saerok connector: you came in and is reading")
	at = at.Add(time.Hour)
	want("an hour later", w.use("me", 100), false)
	at = at.Add(time.Hour)
	want("all at once", w.use("me", 101), true, limit)
	want("a refusal does not count", w.use("me", 100), false)
	at = at.Add(time.Hour)
	want("the day's last", w.use("me", 100), false)
	at = at.Add(time.Hour)
	want("the day is full", w.use("me", 1), true, limit)
	at = at.Add(24 * time.Hour)
	want("the next day", w.use("me", 1), false, in)
	for range 3 {
		w.Alert("stranger", "x")
	}
	want("told once", nil, false, "Saerok connector: x")
}
