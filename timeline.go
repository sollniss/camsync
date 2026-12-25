package camsync

import (
	"slices"
	"sort"
	"time"
)

// DefaultMaxZoneGap is how far in time an observation of the local zone
// reaches when none is given. Zones change only when travelling, so a phone
// photo from the same day is good evidence.
const DefaultMaxZoneGap = 24 * time.Hour

// ZoneObservation is one piece of evidence for the local zone: a photo from
// a device that follows the local zone, with the zone it recorded or the one
// its GPS time implies.
type ZoneObservation struct {
	Instant time.Time     // when the photo was taken, in UTC
	Zone    time.Duration // local UTC offset at that moment
	Photo   *Photo
}

// Wall returns the local wall clock of the observation.
func (o ZoneObservation) Wall() time.Time { return o.Instant.Add(o.Zone) }

// Timeline is the evidence of the local zone over the course of a trip,
// collected from devices that follow it wherever they are: phones set clock
// and zone from the network. A camera's zone setting is no such evidence;
// a camera left on its owner's home zone says nothing about where it was.
type Timeline struct {
	byInstant []ZoneObservation
	byWall    []ZoneObservation
}

// GPSZoneTolerance is how far the difference between a synced clock and GPS
// time may be from the nearest quarter hour, the granularity of real zones,
// and still be read as the zone. A larger remainder means the GPS fix is
// stale, so the photo tells nothing about the zone.
const GPSZoneTolerance = 2 * time.Minute

// ZoneDoubt is how close on the wall clock two observations of different
// zones must be for one of them to be wrong: nobody changes zone and
// photographs on both sides of the change within the same hour of the day,
// short of crossing a border westwards at just that pace.
const ZoneDoubt = time.Hour

// NewTimeline collects the observations from photos, which should come from
// devices that follow the local zone. A photo counts when its effective
// timestamp records a zone, or when it has a GPS time: a synced clock differs
// from GPS time by the zone alone (see GPSZoneTolerance).
//
// A GPS time is not always the time of the photo: some phones record the
// time of an old fix, or one that is a whole hour off, and the zone worked
// out from it is wrong by as much. Such an observation is left out when the
// observations within ZoneDoubt of its wall clock do not bear it out: when
// at least as many of them, itself included, tell another zone as tell its
// own. The observations further away then tell the zone of that moment.
func NewTimeline(photos []*Photo) *Timeline {
	var all []ZoneObservation
	var derived []bool // worked out from a GPS time, as all[i] was
	for _, p := range photos {
		if o, fromGPS, ok := observe(p); ok {
			all, derived = append(all, o), append(derived, fromGPS)
		}
	}
	order := make([]int, len(all))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return all[a].Wall().Compare(all[b].Wall()) })

	t := &Timeline{}
	lo, hi := 0, 0 // the observations within ZoneDoubt of the one at k are order[lo:hi]
	for _, i := range order {
		wall := all[i].Wall()
		for wall.Sub(all[order[lo]].Wall()) > ZoneDoubt {
			lo++
		}
		for hi < len(order) && all[order[hi]].Wall().Sub(wall) <= ZoneDoubt {
			hi++
		}
		if derived[i] {
			same := 0
			for _, j := range order[lo:hi] {
				if all[j].Zone == all[i].Zone {
					same++
				}
			}
			if hi-lo-same >= same {
				continue
			}
		}
		t.byWall = append(t.byWall, all[i])
	}
	t.byInstant = slices.Clone(t.byWall)
	slices.SortStableFunc(t.byInstant, func(a, b ZoneObservation) int { return a.Instant.Compare(b.Instant) })
	return t
}

// observe returns what p tells about the local zone, and whether that was
// worked out from its GPS time rather than recorded.
func observe(p *Photo) (o ZoneObservation, fromGPS, ok bool) {
	if p.Original == nil {
		return ZoneObservation{}, false, false
	}
	if z, ok := p.Original.ZoneOffset(); ok {
		return ZoneObservation{Instant: p.Original.T.Add(-z), Zone: z, Photo: p}, false, true
	}
	if p.GPSTime != nil {
		d := p.Original.T.Sub(*p.GPSTime)
		z := d.Round(15 * time.Minute)
		if z.Abs() <= 14*time.Hour && (d-z).Abs() <= GPSZoneTolerance {
			return ZoneObservation{Instant: p.Original.T.Add(-z), Zone: z, Photo: p}, true, true
		}
	}
	return ZoneObservation{}, false, false
}

// Len returns the number of observations.
func (t *Timeline) Len() int { return len(t.byInstant) }

// Zones returns the distinct zones observed, in ascending order.
func (t *Timeline) Zones() []time.Duration {
	var zs []time.Duration
	for _, o := range t.byInstant {
		zs = append(zs, o.Zone)
	}
	slices.Sort(zs)
	return slices.Compact(zs)
}

// ZoneAt returns the observation closest in time to instant, if one is
// within maxGap.
func (t *Timeline) ZoneAt(instant time.Time, maxGap time.Duration) (ZoneObservation, bool) {
	return nearest(t.byInstant, instant, maxGap, ZoneObservation.instant)
}

// ZoneAtWall returns the observation whose local wall clock is closest to
// wall, if one is within maxGap. It places a photo from a device that
// follows the local zone but did not record it.
func (t *Timeline) ZoneAtWall(wall time.Time, maxGap time.Duration) (ZoneObservation, bool) {
	return nearest(t.byWall, wall, maxGap, ZoneObservation.Wall)
}

func (o ZoneObservation) instant() time.Time { return o.Instant }

func nearest(obs []ZoneObservation, at time.Time, maxGap time.Duration, key func(ZoneObservation) time.Time) (ZoneObservation, bool) {
	k := sort.Search(len(obs), func(i int) bool { return !key(obs[i]).Before(at) })
	best, gap := ZoneObservation{}, maxGap+1
	for _, i := range []int{k - 1, k} {
		if i >= 0 && i < len(obs) {
			if d := key(obs[i]).Sub(at).Abs(); d < gap {
				best, gap = obs[i], d
			}
		}
	}
	return best, gap <= maxGap
}
