package camsync

import (
	"testing"
	"time"
)

func TestTimeline(t *testing.T) {
	berlin := 2 * time.Hour
	gpsAt := func(utc time.Time) *time.Time { return &utc }
	day := tripStart.Add(10 * time.Hour) // UTC
	photos := []*Photo{
		// Recorded zone.
		photoAt("Apple", "iPhone 15", day.Add(berlin), "+02:00", nil),
		// No zone, but a GPS time: the zone is the difference, rounded.
		photoAt("Apple", "iPhone 15", day.Add(3*time.Hour+berlin+20*time.Second), "", gpsAt(day.Add(3*time.Hour))),
		// Flew to Tokyo the next day.
		photoAt("Apple", "iPhone 15", day.Add(24*time.Hour+9*time.Hour), "+09:00", nil),
		// A GPS fix 20 minutes stale: off the quarter-hour grid, so it must
		// not become a +02:15 observation.
		photoAt("Apple", "iPhone 15", day.Add(6*time.Hour+berlin), "", gpsAt(day.Add(6*time.Hour-20*time.Minute))),
		// Nothing to tell the zone.
		photoAt("Apple", "iPhone 15", day.Add(5*time.Hour), "", nil),
		{Camera: "undated"},
	}
	tl := NewTimeline(photos)
	if tl.Len() != 3 {
		t.Fatalf("len = %d", tl.Len())
	}
	if zs := tl.Zones(); len(zs) != 2 || zs[0] != berlin || zs[1] != 9*time.Hour {
		t.Errorf("zones = %v", zs)
	}
	if o, ok := tl.ZoneAt(day.Add(2*time.Hour), DefaultMaxZoneGap); !ok || o.Zone != berlin || o.Photo != photos[1] {
		t.Errorf("afternoon = %+v %v", o, ok)
	}
	if o, ok := tl.ZoneAt(day.Add(20*time.Hour), DefaultMaxZoneGap); !ok || o.Zone != 9*time.Hour {
		t.Errorf("closer to Tokyo = %+v %v", o, ok)
	}
	if _, ok := tl.ZoneAt(day.Add(-2*time.Hour), time.Hour); ok {
		t.Error("observation beyond the gap")
	}
	// By wall clock: 09:00 Tokyo on the next day is the Tokyo photo.
	if o, ok := tl.ZoneAtWall(day.Add(24*time.Hour+9*time.Hour), time.Hour); !ok || o.Zone != 9*time.Hour || !o.Wall().Equal(day.Add(33*time.Hour)) {
		t.Errorf("by wall clock = %+v %v", o, ok)
	}
	if NewTimeline(nil).Len() != 0 {
		t.Error("empty timeline")
	}
}

func TestTimelineDoubtsGPSZones(t *testing.T) {
	gpsAt := func(utc time.Time) *time.Time { return &utc }
	day := tripStart.Add(10 * time.Hour) // UTC
	const berlin = 2 * time.Hour
	// A zone-less phone at +02:00: wall is its clock, off is how far its GPS
	// time is from the truth.
	phone := func(min int, off time.Duration) *Photo {
		at := day.Add(time.Duration(min) * time.Minute)
		return photoAt("Sony", "F3111", at.Add(berlin), "", gpsAt(at.Add(off)))
	}
	// Some fixes are a whole hour early, which reads as +03:00: one among
	// good ones, two against two, and a run of them at the very end.
	photos := []*Photo{
		phone(0, 0), phone(1, 0), phone(2, -time.Hour), phone(3, 0),
		phone(300, 0), phone(301, -time.Hour), phone(302, 0), phone(303, -time.Hour),
		phone(600, 0), phone(601, 0), phone(602, 0), phone(603, 0), phone(604, -time.Hour), phone(605, -time.Hour), phone(606, -time.Hour),
	}
	tl := NewTimeline(photos)
	if zs := tl.Zones(); len(zs) != 1 || zs[0] != berlin || tl.Len() != 7 {
		t.Fatalf("zones = %v of %d observations", zs, tl.Len())
	}
	// Where two said one zone and two the other, neither is believed, and
	// the observations further away tell the zone.
	if o, ok := tl.ZoneAtWall(photos[5].Original.T, DefaultMaxZoneGap); !ok || o.Zone != berlin || o.Photo != photos[3] {
		t.Errorf("between the doubtful ones: %+v %v", o, ok)
	}

	// A recorded zone is not doubted, and outvotes what a GPS time says.
	recorded := photoAt("Apple", "iPhone 15", day.Add(700*time.Minute+3*time.Hour), "+03:00", nil)
	tl = NewTimeline([]*Photo{recorded, phone(700, 0)})
	if zs := tl.Zones(); len(zs) != 1 || zs[0] != 3*time.Hour {
		t.Errorf("recorded against GPS: %v", zs)
	}
	// Flying on changes the zone and the wall clock with it: no doubt there.
	tokyo := photoAt("Sony", "F3111", day.Add(14*time.Hour+9*time.Hour), "", gpsAt(day.Add(14*time.Hour)))
	tl = NewTimeline([]*Photo{phone(0, 0), phone(1, 0), tokyo})
	if zs := tl.Zones(); len(zs) != 2 || tl.Len() != 3 {
		t.Errorf("after a flight: %v of %d", zs, tl.Len())
	}
}
