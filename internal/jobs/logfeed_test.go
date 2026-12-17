package jobs

import "testing"

func woken(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func TestLogFeed_WakesTheReadersOfThatJobOnly(t *testing.T) {
	var feed LogFeed
	mine, stopMine := feed.Subscribe("job-a")
	defer stopMine()
	second, stopSecond := feed.Subscribe("job-a")
	defer stopSecond()
	other, stopOther := feed.Subscribe("job-b")
	defer stopOther()

	feed.Notify("job-a")
	if !woken(mine) || !woken(second) {
		t.Error("a reader of job-a was not woken")
	}
	if woken(other) {
		t.Error("a reader of job-b was woken by job-a")
	}
}

func TestLogFeed_ManyNotificationsAreOneWake(t *testing.T) {
	var feed LogFeed
	wake, stop := feed.Subscribe("job")
	defer stop()
	for range 5 {
		feed.Notify("job") // never blocks, however slow the reader
	}
	if !woken(wake) {
		t.Fatal("no wake after five notifications")
	}
	if woken(wake) {
		t.Error("a backlog of wakes was kept")
	}
}

func TestLogFeed_UnsubscribeEndsTheWakes(t *testing.T) {
	var feed LogFeed
	wake, stop := feed.Subscribe("job")
	stop()
	feed.Notify("job")
	if woken(wake) {
		t.Error("an ended subscription was woken")
	}
	if len(feed.readers) != 0 {
		t.Errorf("the feed keeps %d jobs without readers", len(feed.readers))
	}
}

func TestLogFeed_NotifyWithoutReadersIsHarmless(t *testing.T) {
	var feed LogFeed
	feed.Notify("nobody")
}
