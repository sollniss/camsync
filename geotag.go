package camsync

import (
	"errors"
	"fmt"
	"strings"

	"github.com/sollniss/camsync/xmp"
)

// GeotagMethod is the GPSProcessingMethod camsync writes with an estimated
// position, which tells its estimates apart from measured positions.
const GeotagMethod = "camsync"

// geotagFields are the sidecar properties PlanGeotag writes.
var geotagFields = []xmp.Field{xmp.GPSLatitude, xmp.GPSLongitude, xmp.GPSProcessingMethod}

var (
	// ErrHasPosition reports that a photo already has a measured position.
	ErrHasPosition = errors.New("has a location")
	// ErrStaleEstimate reports that the track no longer reaches a photo
	// whose sidecar holds an earlier estimate. PlanUngeotag removes it.
	ErrStaleEstimate = errors.New("estimate no longer supported")
)

// PlanGeotag plans writing the position track estimates for a photo of
// camera e (see Track.At) to its sidecar, marked with GeotagMethod. A
// previous estimate is replaced when the track now says otherwise; when it
// does not, the error matches ErrUnchanged, and when the track no longer
// reaches the photo at all, ErrStaleEstimate.
//
// Photos with a measured position return ErrHasPosition, with one
// exception: a network location that jumps away from the photos around it
// (see Track.Jump) is replaced by the estimate like a missing one,
// Change.Replaces holding what the image says. The image keeps it, and
// PlanReset brings it back. A jump nothing else reaches is left as it is.
func (c *Clocks) PlanGeotag(e *ClockEstimate, p *Photo, track *Track, opts TrackOptions) (*Change, error) {
	var jump *Position
	off := 0.0
	if p.Position != nil && !p.PositionEstimated {
		d, ok := track.Jump(p.Path, opts)
		if !ok {
			return nil, ErrHasPosition
		}
		jump, off = p.Position, d
	}
	instant, err := c.photoInstant(e, p)
	if err != nil {
		return nil, err
	}
	fix, ok := track.At(instant, opts)
	if !ok {
		o := opts.withDefaults()
		reach := "no located photo within " + FormatSpan(max(o.MaxGap, o.MaxBridge))
		switch {
		case jump != nil:
			return nil, fmt.Errorf("%w that jumps %s away, and %s to replace it", ErrHasPosition, FormatDistance(off), reach)
		case p.PositionEstimated:
			return nil, fmt.Errorf("%w: %s", ErrStaleEstimate, reach)
		}
		return nil, errors.New(reach)
	}
	if p.PositionEstimated {
		lat, lon := p.Position.XMP()
		if nl, nn := fix.XMP(); lat == nl && lon == nn {
			return nil, unchanged("already geotagged")
		}
	}
	lat, lon := fix.XMP()
	fields := xmp.Fields{xmp.GPSLatitude: lat, xmp.GPSLongitude: lon, xmp.GPSProcessingMethod: GeotagMethod}
	addCameraFields(p, fields)
	return &Change{Photo: p, Fields: fields, Fix: &fix, Replaces: jump}, nil
}

// PlanUngeotag plans taking the position camsync estimated for a photo out
// of its sidecar, leaving everything else in it alone. It is how an estimate
// the evidence no longer supports is withdrawn (see ErrStaleEstimate).
func PlanUngeotag(p *Photo) (*Change, error) {
	if p.Err != nil {
		return nil, p.Err
	}
	if !p.PositionEstimated {
		return nil, errors.New("no estimated location to remove")
	}
	return &Change{Photo: p, Fields: xmp.Fields{}, Remove: geotagFields, Withdrawn: true}, nil
}

// String describes the fix for people: "54.4250000, 13.4350000 (between
// IMG_0001.JPG and IMG_0002.JPG, 2m, 130m apart)", or "(along track.gpx,
// 4s, 12m apart)" for a position on a GPS track.
func (f Fix) String() string {
	var b strings.Builder
	b.WriteString(f.Position.String())
	b.WriteString(" (")
	switch {
	case f.Interpolated && f.From == f.To:
		b.WriteString("along ")
		b.WriteString(baseName(f.From))
	case f.Interpolated:
		b.WriteString("between ")
		b.WriteString(baseName(f.From))
		b.WriteString(" and ")
		b.WriteString(baseName(f.To))
	default:
		b.WriteString("from ")
		b.WriteString(baseName(f.From))
	}
	b.WriteString(", ")
	b.WriteString(FormatSpan(f.Gap))
	if f.Interpolated {
		b.WriteString(", ")
		b.WriteString(FormatDistance(f.Distance))
		b.WriteString(" apart")
	}
	b.WriteByte(')')
	return b.String()
}

// baseName returns the last element of a path in either slash convention.
func baseName(path string) string {
	if path == "" {
		return "?"
	}
	if i := strings.LastIndexAny(path, `/\`); i >= 0 {
		return path[i+1:]
	}
	return path
}
