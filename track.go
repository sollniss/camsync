package camsync

import (
	"slices"
	"sort"
	"sync"
	"time"
)

// Defaults of TrackOptions.
const (
	// DefaultMaxPositionGap is how far in time a located photo reaches on its
	// own: a few minutes of walking.
	DefaultMaxPositionGap = 5 * time.Minute
	// DefaultMaxBridge is how far apart in time the located photos before
	// and after may be when they are also close in space: someone who
	// photographed the same square twice in a quarter of an hour was there
	// in between.
	DefaultMaxBridge = 15 * time.Minute
	// DefaultBridgeDistance is how close in space those photos must be.
	DefaultBridgeDistance = 1000 // metres
	// DefaultMaxSpeed is how fast, in km/h, a device may seem to move
	// between two observations before a network location among them is
	// doubted: faster than a car on a motorway.
	DefaultMaxSpeed = 150
	// JumpDistance is how far apart, in metres, two observations must be
	// for the speed between them to count. Network locations wander a few
	// hundred metres from one photo to the next without being wrong.
	JumpDistance = 1000
	// jumpReturn is how close to where it was a path must come back after a
	// jump, as a share of how far it jumped, for the jump to be the outlier
	// rather than one of several positions that contradict each other.
	jumpReturn = 0.25
	// A flight covers any distance at flightSpeed, in km/h, after
	// flightGround spent getting into the air and back out of it, which is
	// what keeps a network location a few kilometres off from passing for
	// one: no hop of minutes is a flight.
	flightSpeed  = 1000
	flightGround = 20 * time.Minute
)

// PositionObservation is a measured position at a known moment: a photo
// with GPS data, or a point of a GPS track.
type PositionObservation struct {
	Instant time.Time // UTC
	Position
	Source string // the photo's path, or the track file
	// Coarse marks a network location rather than a satellite fix (see
	// Photo.PositionCoarse), which is doubted when it does not fit the
	// observations around it (see TrackOptions.MaxSpeed).
	Coarse bool
}

// Track is the measured positions the evidence PlanGeotag places other
// photos with, kept as one path per device: a position between two
// observations is only plausible along the path of one device, not between
// two people photographing in different places. Positions camsync estimated
// are never part of it.
//
// A network location counts only as long as it fits its path: one the path
// jumps to and back from is left out (see TrackOptions.MaxSpeed and Jump).
type Track struct {
	paths [][]PositionObservation // per device, by instant

	mu      sync.Mutex
	settled *settled // the paths without their jumps, at the speed last asked for
}

// settled is the paths of a track with the jumps taken out.
type settled struct {
	speed float64 // km/h
	paths [][]PositionObservation
	jumps map[string]float64 // source of an observation left out -> metres off its path
}

// Track collects the photos of all cameras that have a measured position.
// A photo's moment is its GPS time when it has one, since the position was
// fixed then, and otherwise the moment its camera's clock says (see
// Clocks.Instant), so run shift for clock errors first. GPS tracks are
// added with Track.Add.
func (c *Clocks) Track() *Track {
	t := &Track{}
	for i := range c.Cameras {
		e := &c.Cameras[i]
		var path []PositionObservation
		for _, p := range e.Group.Photos {
			if p.Position == nil || p.PositionEstimated {
				continue
			}
			instant, ok := time.Time{}, false
			if p.GPSTime != nil {
				instant, ok = *p.GPSTime, true
			} else if !c.WallClocks {
				instant, ok = c.Instant(e, p)
			}
			if ok {
				path = append(path, PositionObservation{Instant: instant, Position: *p.Position, Source: p.Path, Coarse: p.PositionCoarse})
			}
		}
		t.Add(path)
	}
	return t
}

// Add adds the path of one device: its observations, in any order. Empty
// paths are ignored.
func (t *Track) Add(path []PositionObservation) {
	if len(path) == 0 {
		return
	}
	path = slices.Clone(path)
	slices.SortStableFunc(path, func(a, b PositionObservation) int { return a.Instant.Compare(b.Instant) })
	t.mu.Lock()
	defer t.mu.Unlock()
	t.paths = append(t.paths, path)
	t.settled = nil
}

// Len returns the number of observations, jumps included.
func (t *Track) Len() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for _, p := range t.paths {
		n += len(p)
	}
	return n
}

// TrackOptions controls Track.At; zero values select the defaults.
type TrackOptions struct {
	MaxGap         time.Duration
	MaxBridge      time.Duration
	BridgeDistance float64 // metres
	// MaxDistance, if positive, refuses to interpolate between observations
	// further apart than this many metres; the nearest one within MaxGap is
	// copied instead. Zero sets no limit.
	MaxDistance float64
	// MaxSpeed is how fast, in km/h, a device may seem to move between two
	// observations more than JumpDistance apart when one of them is a
	// network location, which can be kilometres off. Two satellite fixes
	// are believed at any speed, and so is a hop that took as long as a
	// flight over that distance does.
	//
	// Network locations that the path reaches and leaves faster than this,
	// only to come back to where it was, are left out of the track: see
	// Track.Jump. Where a hop is too fast without that, nothing tells which
	// end is wrong, so no position is made up between the two and a network
	// location among them places nothing on that side.
	MaxSpeed float64
}

func (o TrackOptions) withDefaults() TrackOptions {
	if o.MaxGap <= 0 {
		o.MaxGap = DefaultMaxPositionGap
	}
	if o.MaxBridge <= 0 {
		o.MaxBridge = DefaultMaxBridge
	}
	if o.BridgeDistance <= 0 {
		o.BridgeDistance = DefaultBridgeDistance
	}
	if o.MaxSpeed <= 0 {
		o.MaxSpeed = DefaultMaxSpeed
	}
	return o
}

// settle returns the paths without their jumps at speed, in km/h. The work
// is kept for the next call, since every photo asks at the same speed.
func (t *Track) settle(speed float64) *settled {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s := t.settled; s != nil && s.speed == speed {
		return s
	}
	s := &settled{speed: speed, jumps: map[string]float64{}}
	for _, path := range t.paths {
		s.paths = append(s.paths, withoutJumps(path, speed/3.6, s.jumps))
	}
	t.settled = s
	return s
}

// coverable reports whether d metres can be covered in dt: on the ground at
// speed, in metres per second, or in the air in that many flights.
func coverable(d float64, dt time.Duration, speed float64, flights int) bool {
	air := dt - time.Duration(flights)*flightGround
	return d <= speed*dt.Seconds() || d <= flightSpeed/3.6*air.Seconds()
}

// tooFast reports whether getting from a to b, the later of the two, means
// covering more than JumpDistance faster than speed, in metres per second,
// and faster than a flight, with a network location at either end.
func tooFast(a, b *PositionObservation, speed float64) bool {
	if !a.Coarse && !b.Coarse {
		return false
	}
	d := a.DistanceTo(b.Position)
	return d > JumpDistance && !coverable(d, b.Instant.Sub(a.Instant), speed, 1)
}

// withoutJumps returns path without the network locations that jump: a run
// of them that the path reaches and leaves faster than speed, in metres per
// second, coming back to where it was (see jumpReturn), and that could not
// have been visited in the time between the observation before it and the
// one after, on the ground or in two flights. The last condition keeps the
// photos of a trip whose two ends do not fit, say for a clock in the wrong
// zone: there was time to go there and come back.
// A run that the path does not come back from is one of several positions
// contradicting each other and stays; Track.At makes nothing up across
// such a hop. Where several runs qualify the shortest goes, the outlier
// being the one that is outnumbered, and the path is looked at again, since
// the runs around it may now join. The sources of the observations left out
// are added to jumps with their distance from the nearer of the two
// neighbours.
func withoutJumps(path []PositionObservation, speed float64, jumps map[string]float64) []PositionObservation {
	for {
		starts := []int{0} // a run starts after every hop that is too fast
		for i := 1; i < len(path); i++ {
			if tooFast(&path[i-1], &path[i], speed) {
				starts = append(starts, i)
			}
		}
		lo, hi := 0, 0
		for k := 1; k+1 < len(starts); k++ {
			from, to := starts[k], starts[k+1]
			if lo != hi && to-from >= hi-lo {
				continue
			}
			before, after := &path[from-1], &path[to]
			out, back := before.DistanceTo(path[from].Position), path[to-1].DistanceTo(after.Position)
			satellite := slices.ContainsFunc(path[from:to], func(o PositionObservation) bool { return !o.Coarse })
			if satellite || before.DistanceTo(after.Position) > jumpReturn*min(out, back) || tooFast(before, after, speed) ||
				coverable(out+back, after.Instant.Sub(before.Instant), speed, 2) {
				continue
			}
			lo, hi = from, to
		}
		if lo == hi {
			return path
		}
		before, after := path[lo-1].Position, path[hi].Position
		for _, o := range path[lo:hi] {
			jumps[o.Source] = min(o.DistanceTo(before), o.DistanceTo(after))
		}
		path = slices.Concat(path[:lo], path[hi:])
	}
}

// Jump reports whether the observation from source, the path of a photo, is
// left out of the track because its network location jumps (see
// TrackOptions.MaxSpeed), and how far it is from the nearer of the
// observations it jumps away from, in metres.
func (t *Track) Jump(source string, opts TrackOptions) (float64, bool) {
	d, ok := t.settle(opts.withDefaults().MaxSpeed).jumps[source]
	return d, ok
}

// Jumps returns the number of observations left out as jumps.
func (t *Track) Jumps(opts TrackOptions) int {
	return len(t.settle(opts.withDefaults().MaxSpeed).jumps)
}

// Fix is an estimated position.
type Fix struct {
	Position
	// Gap is how far in time the estimate reaches: the larger distance to
	// the observations used.
	Gap time.Duration
	// Interpolated reports that the position lies between two observations;
	// otherwise it is copied from the nearest one.
	Interpolated bool
	// Distance is how far apart, in metres, the two observations of an
	// interpolated position are: the room the true position had to stray
	// from the line between them. It is zero for a copied position.
	Distance float64
	From     string // source of the observation before, or the one copied
	To       string // source of the observation after, when interpolated
}

// At estimates the position at instant from the path of every device, jumps
// left out, and returns the estimate that reaches least far in time. Along
// one path, the position is interpolated between the observation before and
// the one after when both are within MaxGap, or both within MaxBridge and
// no more than BridgeDistance apart, unless they are more than MaxDistance
// apart; otherwise the nearest observation within MaxGap is copied. Between
// two observations further apart than MaxSpeed allows only a satellite fix
// is copied. It reports false when no path has an estimate.
func (t *Track) At(instant time.Time, opts TrackOptions) (Fix, bool) {
	opts = opts.withDefaults()
	var best Fix
	found := false
	for _, path := range t.settle(opts.MaxSpeed).paths {
		if f, ok := pathAt(path, instant, opts); ok && (!found || f.Gap < best.Gap) {
			best, found = f, true
		}
	}
	return best, found
}

func pathAt(path []PositionObservation, instant time.Time, opts TrackOptions) (Fix, bool) {
	k := sort.Search(len(path), func(i int) bool { return !path[i].Instant.Before(instant) })
	var prev, next *PositionObservation
	if k > 0 {
		prev = &path[k-1]
	}
	if k < len(path) {
		next = &path[k]
	}
	if next != nil && next.Instant.Equal(instant) {
		return Fix{Position: next.Position, From: next.Source}, true
	}
	switch {
	case prev == nil || next == nil:
	case tooFast(prev, next, opts.MaxSpeed/3.6):
		// The two contradict each other and nothing around them says which
		// one is kilometres off. A satellite fix is not the one.
		if prev.Coarse {
			prev = nil
		}
		if next.Coarse {
			next = nil
		}
	default:
		dp, dn := instant.Sub(prev.Instant), next.Instant.Sub(instant)
		dist := prev.DistanceTo(next.Position)
		near := dp <= opts.MaxGap && dn <= opts.MaxGap
		bridge := dp <= opts.MaxBridge && dn <= opts.MaxBridge && dist <= opts.BridgeDistance
		if (near || bridge) && (opts.MaxDistance <= 0 || dist <= opts.MaxDistance) {
			f := float64(dp) / float64(dp+dn)
			return Fix{Position: prev.Towards(next.Position, f), Gap: max(dp, dn), Interpolated: true, Distance: dist, From: prev.Source, To: next.Source}, true
		}
	}
	var best *PositionObservation
	gap := opts.MaxGap + 1
	for _, o := range []*PositionObservation{prev, next} {
		if o != nil {
			if d := o.Instant.Sub(instant).Abs(); d < gap {
				best, gap = o, d
			}
		}
	}
	if best == nil {
		return Fix{}, false
	}
	return Fix{Position: best.Position, Gap: gap, From: best.Source}, true
}
