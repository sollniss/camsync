package camsync

import (
	"fmt"
	"strings"
	"time"
)

// Zone is a time zone as a user names it: a fixed UTC offset such as
// "+02:00", or a zone of the IANA time zone database such as
// "Europe/Berlin", whose offset follows its daylight saving time. One fixed
// offset is wrong for half the photos of a folder that spans such a change;
// the name gets each of them right. The zero value is no zone.
type Zone struct {
	tz  string         // "Z" or "+hh:mm" for a fixed offset
	loc *time.Location // set for a zone given by name
}

// FixedZone returns the zone with the same UTC offset all year.
func FixedZone(offset time.Duration) Zone { return Zone{tz: FormatZone(offset)} }

// LoadZone parses a zone given as a UTC offset in any form ParseZone
// accepts, or by its name in the time zone database: the system's, or the
// one a program embeds by importing time/tzdata. Names are spelled as the
// database spells them, "Europe/Berlin" or "Asia/Tokyo".
func LoadZone(v string) (Zone, error) {
	v = strings.TrimSpace(v)
	if v == "" || strings.ContainsAny(v[:1], "+-0123456789") || strings.EqualFold(v, "Z") || strings.EqualFold(v, "UTC") {
		tz, err := ParseZone(v)
		return Zone{tz: tz}, err
	}
	// "Local" is the zone of the machine camsync runs on, which says nothing
	// about where a photo was taken.
	if loc, err := time.LoadLocation(v); err == nil && !strings.EqualFold(v, "Local") {
		return Zone{loc: loc}, nil
	}
	return Zone{}, fmt.Errorf("unknown time zone %q (use an offset like +02:00 or a name like Europe/Berlin)", v)
}

// IsZero reports whether z is no zone.
func (z Zone) IsZero() bool { return z.tz == "" && z.loc == nil }

// String returns the zone as it was given: "+02:00", "Z" or the name.
func (z Zone) String() string {
	if z.loc != nil {
		return z.loc.String()
	}
	return z.tz
}

// At returns the UTC offset in force in the zone at instant.
func (z Zone) At(instant time.Time) time.Duration {
	if z.loc == nil {
		d, _ := Stamp{TZ: z.tz}.ZoneOffset()
		return d
	}
	_, off := instant.In(z.loc).Zone()
	return time.Duration(off) * time.Second
}

// AtWall returns the UTC offset in force when the clocks of the zone show
// wall, a wall clock held in UTC like Stamp.T. The hour that clocks skip or
// repeat when daylight saving time changes belongs to one of the two
// offsets around it.
func (z Zone) AtWall(wall time.Time) time.Duration {
	if z.loc == nil {
		return z.At(wall)
	}
	y, mo, d := wall.Date()
	h, mi, s := wall.Clock()
	_, off := time.Date(y, mo, d, h, mi, s, 0, z.loc).Zone()
	return time.Duration(off) * time.Second
}

// designator returns what the zone puts behind an XMP date showing wall:
// the fixed offset as given, or the offset a named zone has then.
func (z Zone) designator(wall time.Time) string {
	if z.loc == nil {
		return z.tz
	}
	return FormatZone(z.AtWall(wall))
}

// clockZone returns z as the zone a caller set for a camera's clock.
func (z Zone) clockZone() ClockZone {
	if z.loc != nil {
		return ClockZone{Source: ZoneFromUser, Location: z.loc}
	}
	return ClockZone{Zone: z.At(time.Time{}), Source: ZoneFromUser}
}
