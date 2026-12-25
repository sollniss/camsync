package camsync

import (
	"testing"
	"time"
	_ "time/tzdata" // the tests must not depend on the system's zone database

	"github.com/sollniss/camsync/xmp"
)

func TestLoadZone(t *testing.T) {
	for in, want := range map[string]string{"+02:00": "+02:00", "-0530": "-05:30", "z": "Z", "UTC": "Z", " Europe/Berlin ": "Europe/Berlin", "Asia/Tokyo": "Asia/Tokyo"} {
		if z, err := LoadZone(in); err != nil || z.String() != want || z.IsZero() {
			t.Errorf("LoadZone(%q) = %q, %v; want %q", in, z, err, want)
		}
	}
	for _, bad := range []string{"", "CEST", "Local", "local", "Europe/Nowhere", "+25:00", "2", "../etc/passwd"} {
		if z, err := LoadZone(bad); err == nil || !z.IsZero() {
			t.Errorf("LoadZone(%q) = %q, should fail", bad, z)
		}
	}

	// A fixed offset is the same all year.
	fixed := FixedZone(-90 * time.Minute)
	summer, winter := time.Date(2024, 7, 1, 12, 0, 0, 0, time.UTC), time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC)
	if fixed.String() != "-01:30" || fixed.At(summer) != -90*time.Minute || fixed.AtWall(winter) != -90*time.Minute || fixed.designator(winter) != "-01:30" {
		t.Errorf("fixed zone: %q %v %v", fixed, fixed.At(summer), fixed.AtWall(winter))
	}
	if z, _ := LoadZone("Z"); z.designator(summer) != "Z" || z.At(summer) != 0 {
		t.Errorf("Z: %q %v", z.designator(summer), z.At(summer))
	}

	// A named zone follows its daylight saving time, which began in Berlin
	// on 31 March 2024 at 01:00 UTC, when clocks went from 02:00 to 03:00,
	// and ended on 27 October at 01:00 UTC.
	berlin, err := LoadZone("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		at   time.Time
		want time.Duration
	}{
		{winter, time.Hour}, {summer, 2 * time.Hour},
		{time.Date(2024, 3, 31, 0, 59, 59, 0, time.UTC), time.Hour}, {time.Date(2024, 3, 31, 1, 0, 0, 0, time.UTC), 2 * time.Hour},
		{time.Date(2024, 10, 27, 0, 59, 59, 0, time.UTC), 2 * time.Hour}, {time.Date(2024, 10, 27, 1, 0, 0, 0, time.UTC), time.Hour},
	} {
		if got := berlin.At(c.at); got != c.want {
			t.Errorf("Berlin at %s = %v, want %v", c.at, got, c.want)
		}
	}
	for _, c := range []struct {
		wall time.Time
		want string
	}{
		{winter, "+01:00"}, {summer, "+02:00"},
		{time.Date(2024, 3, 31, 1, 59, 59, 0, time.UTC), "+01:00"}, {time.Date(2024, 3, 31, 3, 0, 0, 0, time.UTC), "+02:00"},
		{time.Date(2024, 10, 27, 1, 59, 59, 0, time.UTC), "+02:00"}, {time.Date(2024, 10, 27, 3, 0, 0, 0, time.UTC), "+01:00"},
	} {
		if got := berlin.designator(c.wall); got != c.want {
			t.Errorf("Berlin showing %s = %v, want %v", c.wall, got, c.want)
		}
	}
	if (Zone{}).String() != "" || !(Zone{}).IsZero() {
		t.Error("zero zone")
	}
}

func TestNamedZones(t *testing.T) {
	berlin, err := LoadZone("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	// Stamped on a year of zone-less photos, the name gives winter and
	// summer their own offsets, where a fixed offset gives both the same.
	winter := photoAt("SONY", "ILCE-7M3", time.Date(2024, 1, 10, 12, 0, 0, 0, time.UTC), "", nil)
	summer := photoAt("SONY", "ILCE-7M3", time.Date(2024, 7, 10, 12, 0, 0, 0, time.UTC), "", nil)
	dig := summer.Original.Add(-200 * 24 * time.Hour) // digitized on a winter day
	summer.Digitized = &dig
	for p, want := range map[*Photo]string{winter: "2024-01-10 12:00:00 +01:00", summer: "2024-07-10 12:00:00 +02:00"} {
		ch, err := PlanShift(p, Shift{Zone: berlin})
		if err != nil || ch.NewOriginal.String() != want {
			t.Errorf("shift to Berlin: %v %v, want %s", ch, err, want)
		}
		if ch, err := PlanShift(p, Shift{Zone: FixedZone(2 * time.Hour)}); err != nil || ch.NewOriginal.TZ != "+02:00" {
			t.Errorf("shift to +02:00: %v %v", ch, err)
		}
	}
	ch, err := PlanShift(summer, Shift{By: time.Hour, Zone: berlin})
	if err != nil || ch.NewOriginal.XMP() != "2024-07-10T13:00:00+02:00" || ch.Fields[xmp.DateTimeDigitized] != "2023-12-23T13:00:00+01:00" {
		t.Errorf("shifted and stamped: %+v %v", ch, err)
	}

	// A camera kept on Berlin time all year: the same wall clock is an hour
	// earlier in summer, and localizing it elsewhere keeps the moment.
	cam := &Group{Camera: "SONY ILCE-7M3", Photos: []*Photo{winter, summer}}
	phone := &Group{Camera: "Apple iPhone 15", Photos: []*Photo{
		photoAt("Apple", "iPhone 15", time.Date(2024, 1, 10, 20, 0, 0, 0, time.UTC), "+09:00", nil),
		photoAt("Apple", "iPhone 15", time.Date(2024, 7, 10, 19, 0, 0, 0, time.UTC), "+09:00", nil),
	}}
	clocks := EstimateClocks([]*Group{cam, phone}, ClockOptions{ClockZones: map[*Group]Zone{cam: berlin}})
	e := clocks.Estimate(cam)
	if e.ClockZone.Source != ZoneFromUser || e.ClockZone.String() != "Europe/Berlin" {
		t.Errorf("clock zone = %+v", e.ClockZone)
	}
	for p, want := range map[*Photo]time.Time{winter: time.Date(2024, 1, 10, 11, 0, 0, 0, time.UTC), summer: time.Date(2024, 7, 10, 10, 0, 0, 0, time.UTC)} {
		if got, ok := clocks.Instant(e, p); !ok || !got.Equal(want) {
			t.Errorf("instant of %s = %v %v, want %v", p.Original, got, ok, want)
		}
	}
	for p, want := range map[*Photo]string{winter: "2024-01-10 20:00:00 +09:00", summer: "2024-07-10 19:00:00 +09:00"} {
		if ch, err := clocks.PlanLocalize(e, p, LocalizeOptions{}); err != nil || ch.NewOriginal.String() != want {
			t.Errorf("localized %s: %v %v, want %s", p.Original, ch, err, want)
		}
	}
	if z := FixedZone(9 * time.Hour).clockZone(); z != (ClockZone{Zone: 9 * time.Hour, Source: ZoneFromUser}) || z.String() != "+09:00" {
		t.Errorf("fixed clock zone = %+v", z)
	}
}
