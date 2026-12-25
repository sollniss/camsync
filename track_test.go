package camsync

import (
	"testing"
	"time"
)

func TestTrackAt(t *testing.T) {
	at := func(min int) time.Time { return tripStart.Add(time.Duration(min) * time.Minute) }
	obs := func(min int, lat, lon float64, name string) PositionObservation {
		return PositionObservation{Instant: at(min), Position: Position{lat, lon}, Source: "/trip/" + name}
	}
	// A square visited twice, then a train ride of 30 km.
	track := &Track{}
	track.Add([]PositionObservation{
		obs(30, 54.27, 13.001, "d.jpg"), // 30 km north; Add sorts
		obs(0, 54.0, 13.0, "a.jpg"),
		obs(12, 54.001, 13.001, "b.jpg"), // 130 m away
		obs(20, 54.001, 13.001, "c.jpg"),
	})
	for _, c := range []struct {
		min          int
		ok           bool
		interpolated bool
		want         Position
		gap          time.Duration
	}{
		{3, true, true, Position{54.00025, 13.00025}, 9 * time.Minute}, // bridge: close in space
		{16, true, true, Position{54.001, 13.001}, 4 * time.Minute},    // both within 5m
		{23, true, false, Position{54.001, 13.001}, 3 * time.Minute},   // far apart: copy the nearest
		{26, true, false, Position{54.27, 13.001}, 4 * time.Minute},    //
		{40, false, false, Position{}, 0},                              // beyond the last photo
		{-4, true, false, Position{54.0, 13.0}, 4 * time.Minute},       // before the first
		{12, true, false, Position{54.001, 13.001}, 0},                 // exactly on an observation
	} {
		fix, ok := track.At(at(c.min), TrackOptions{})
		if ok != c.ok || fix.Interpolated != c.interpolated || (ok && (fix.DistanceTo(c.want) > 0.5 || fix.Gap != c.gap)) {
			t.Errorf("minute %d: %+v %v", c.min, fix, ok)
		}
	}
	fix, _ := track.At(at(3), TrackOptions{})
	if s := fix.String(); s != "54.0002500, 13.0002500 (between a.jpg and b.jpg, 9m, 129m apart)" {
		t.Errorf("String = %q", s)
	}
	// Without the bridge the nearest photo, three minutes away, is copied.
	if fix, ok := track.At(at(3), TrackOptions{BridgeDistance: 50}); !ok || fix.Interpolated || fix.From != "/trip/a.jpg" || fix.Distance != 0 {
		t.Errorf("bridge beyond the distance: %+v %v", fix, ok)
	}
	if _, ok := track.At(at(6), TrackOptions{BridgeDistance: 50}); ok {
		t.Error("nothing within 5m without the bridge")
	}
	// A distance limit turns the bridge into a copy of the nearest photo.
	if fix, ok := track.At(at(3), TrackOptions{MaxDistance: 100}); !ok || fix.Interpolated || fix.From != "/trip/a.jpg" {
		t.Errorf("distance limit: %+v %v", fix, ok)
	}
	if fix, ok := track.At(at(3), TrackOptions{MaxDistance: 200}); !ok || !fix.Interpolated {
		t.Errorf("generous distance limit: %+v %v", fix, ok)
	}
}

func TestTrackKeepsPathsApart(t *testing.T) {
	at := func(min int) time.Time { return tripStart.Add(time.Duration(min) * time.Minute) }
	obs := func(min int, lat float64, name string) PositionObservation {
		return PositionObservation{Instant: at(min), Position: Position{lat, 13}, Source: name}
	}
	// A phone walking, and a second camera 11 km away shortly after.
	track := &Track{}
	track.Add([]PositionObservation{obs(0, 54.4, "phone0"), obs(8, 54.4072, "phone8")})
	track.Add([]PositionObservation{obs(14, 54.5, "far14")})
	track.Add(nil)
	if track.Len() != 3 {
		t.Errorf("len = %d", track.Len())
	}
	// Minute 6: along the phone's path.
	fix, ok := track.At(at(6), TrackOptions{})
	if !ok || !fix.Interpolated || fix.From != "phone0" || fix.To != "phone8" || fix.Gap != 6*time.Minute {
		t.Errorf("minute 6 = %+v", fix)
	}
	// Minute 12: phone8 and far14 are both near, but no point between two
	// devices is made up; the nearer photo in time is copied.
	fix, ok = track.At(at(12), TrackOptions{})
	if !ok || fix.Interpolated || fix.From != "far14" || fix.Gap != 2*time.Minute {
		t.Errorf("minute 12 = %+v", fix)
	}
}

func TestTrackJumps(t *testing.T) {
	at := func(sec int) time.Time { return tripStart.Add(time.Duration(sec) * time.Second) }
	fix := func(coarse bool) func(sec int, lat float64, name string) PositionObservation {
		return func(sec int, lat float64, name string) PositionObservation {
			return PositionObservation{Instant: at(sec), Position: Position{lat, 13}, Source: name, Coarse: coarse}
		}
	}
	net, sat := fix(true), fix(false)
	one := func(obs ...PositionObservation) *Track {
		track := &Track{}
		track.Add(obs)
		return track
	}

	// A phone on a square whose network location is 22 km off for one
	// moment, two frames of it.
	track := one(net(0, 54.0, "a0"), net(60, 54.0005, "a1"), net(120, 54.2, "far0"), net(125, 54.2, "far1"), net(180, 54.001, "a2"), net(240, 54.001, "a3"))
	if n := track.Jumps(TrackOptions{}); n != 2 || track.Len() != 6 {
		t.Errorf("jumps = %d of %d", n, track.Len())
	}
	if d, ok := track.Jump("far1", TrackOptions{}); !ok || d < 22000 || d > 22300 {
		t.Errorf("far1: %v %v", d, ok)
	}
	if _, ok := track.Jump("a1", TrackOptions{}); ok {
		t.Error("a1 does not jump")
	}
	// The moment in between lies on the square, not 11 km up the road.
	if f, ok := track.At(at(150), TrackOptions{}); !ok || !f.Interpolated || f.From != "a1" || f.To != "a2" || f.DistanceTo(Position{54.00088, 13}) > 5 {
		t.Errorf("between the neighbours: %+v %v", f, ok)
	}
	// A speed nothing exceeds believes every location, as before.
	fast := TrackOptions{MaxSpeed: 1e6}
	if f, ok := track.At(at(150), fast); track.Jumps(fast) != 0 || !ok || f.From != "far1" || f.To != "a2" {
		t.Errorf("generous speed: %+v %v", f, ok)
	}

	// The same jump with a satellite fix in it is no jump. The hops stay
	// too fast: nothing is made up across them, and of the two ends only
	// the satellite fix is copied.
	track = one(net(0, 54.0, "a0"), net(60, 54.0005, "a1"), sat(120, 54.2, "far0"), net(125, 54.2, "far1"), net(180, 54.001, "a2"), net(240, 54.001, "a3"))
	if n := track.Jumps(TrackOptions{}); n != 0 {
		t.Errorf("satellite fix: %d jumps", n)
	}
	if f, ok := track.At(at(90), TrackOptions{}); !ok || f.Interpolated || f.From != "far0" || f.Gap != 30*time.Second {
		t.Errorf("next to a satellite fix: %+v %v", f, ok)
	}
	if f, ok := track.At(at(150), TrackOptions{}); ok {
		t.Errorf("between two network locations too far apart: %+v", f)
	}

	// Of several runs that qualify the shortest goes: the two frames far
	// away, not the three on the square between them.
	track = one(net(0, 54.0, "a0"), net(60, 54.0, "a1"), net(120, 54.2, "far0"), net(180, 54.0, "a2"), net(240, 54.0, "a3"), net(300, 54.0, "a4"),
		net(360, 54.2, "far1"), net(420, 54.0, "a5"), net(480, 54.0, "a6"))
	_, far0 := track.Jump("far0", TrackOptions{})
	_, far1 := track.Jump("far1", TrackOptions{})
	if n := track.Jumps(TrackOptions{}); n != 2 || !far0 || !far1 {
		t.Errorf("two jumps: %d %v %v", n, far0, far1)
	}

	// A hop that took as long as a flight is one: the photos at both ends
	// place their neighbours, and the days abroad are no jump even though
	// nobody gets there and back on the ground in that time. The same hop
	// in ten minutes is no flight.
	flight := one(net(0, 35.0, "home0"), net(10*3600, -35.0, "away0"), net(40*3600, -35.0, "away1"), net(50*3600, 35.0, "home1"))
	if n := flight.Jumps(TrackOptions{}); n != 0 {
		t.Errorf("flight: %d jumps", n)
	}
	for sec, from := range map[int]string{48: "home0", 10*3600 - 7: "away0", 40*3600 + 60: "away1"} {
		if f, ok := flight.At(at(sec), TrackOptions{}); !ok || f.Interpolated || f.From != from {
			t.Errorf("next to a flight at %d: %+v %v", sec, f, ok)
		}
	}
	hop := one(net(0, 35.0, "home0"), net(600, -35.0, "away0"), net(40*3600, -35.0, "away1"))
	if f, ok := hop.At(at(48), TrackOptions{}); ok {
		t.Errorf("next to a hop faster than a flight: %+v", f)
	}
	// Ends that do not fit do not cost a trip its photos, when there was
	// time to fly there and back.
	trip := one(net(0, 35.0, "home0"), net(600, -35.0, "away0"), net(40*3600, -35.0, "away1"), net(40*3600+600, 35.0, "home1"))
	if n := trip.Jumps(TrackOptions{}); n != 0 {
		t.Errorf("trip: %d jumps", n)
	}

	// No jumps: an hour 22 km away, reached and left too fast, which there
	// was time to drive to and back from; three network locations that
	// contradict each other, none more than the others; two satellite fixes
	// on a fast train.
	stay := one(net(0, 54.0, "home0"), net(300, 54.2, "away0"), net(3600, 54.2, "away1"), net(3900, 54.0, "home1"))
	apart := one(net(0, 54.0, "x"), net(60, 54.2, "y"), net(120, 54.4, "z"))
	train := one(sat(0, 54.0, "x"), sat(60, 54.2, "y"))
	if stay.Jumps(TrackOptions{}) != 0 || apart.Jumps(TrackOptions{}) != 0 || train.Jumps(TrackOptions{}) != 0 {
		t.Errorf("jumps: stay %d, apart %d, train %d", stay.Jumps(TrackOptions{}), apart.Jumps(TrackOptions{}), train.Jumps(TrackOptions{}))
	}
	if f, ok := apart.At(at(30), TrackOptions{}); ok {
		t.Errorf("between contradicting network locations: %+v", f)
	}
	if f, ok := train.At(at(30), TrackOptions{}); !ok || !f.Interpolated {
		t.Errorf("between satellite fixes: %+v %v", f, ok)
	}

	// A path added later is settled too.
	track = one(net(0, 54.0, "a0"))
	if track.Jumps(TrackOptions{}) != 0 {
		t.Error("single observation")
	}
	track.Add([]PositionObservation{net(0, 54.0, "b0"), net(60, 54.2, "bfar"), net(120, 54.0, "b1")})
	if _, ok := track.Jump("bfar", TrackOptions{}); !ok {
		t.Error("jump of a path added after settling")
	}
}
