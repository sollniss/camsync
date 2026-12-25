package camsync

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sollniss/camsync/exif"
	"github.com/sollniss/camsync/internal/testimg"
	"github.com/sollniss/camsync/xmp"
)

func TestGeotag(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2017, 8, 10, 8, 0, 0, 0, time.UTC) // 10:00 in Rügen
	write := func(name string, tiff []byte) {
		t.Helper()
		mustWrite(t, filepath.Join(dir, name), testimg.JPEG(tiff))
	}
	// The phone walks north, 100 m per minute, with GPS.
	for i := range 3 {
		utc := start.Add(time.Duration(i*4) * time.Minute)
		write(fmt.Sprintf("IMG_%d.JPG", i), testimg.BuildTIFF(binary.LittleEndian,
			[]testimg.Entry{testimg.ASCII(exif.TagMake, "HTC"), testimg.ASCII(exif.TagModel, "HTC Desire 500"),
				testimg.GPSAt(binary.LittleEndian, utc.Format("2006:01:02"), utc.Hour(), utc.Minute(), 0, 54.4+float64(i)*4*0.0009, 13.43)},
			[]testimg.Entry{testimg.ASCII(exif.TagDateTimeOriginal, utc.Add(2*time.Hour).Format("2006:01:02 15:04:05"))}))
	}
	// The camera on Japan time photographs in between and much later.
	for _, m := range []int{2, 6, 60} {
		wall := start.Add(time.Duration(m)*time.Minute + 9*time.Hour).Format("2006:01:02 15:04:05")
		write(fmt.Sprintf("CAN_%03d.JPG", m), testimg.BuildTIFF(binary.LittleEndian,
			[]testimg.Entry{testimg.ASCII(exif.TagMake, "Canon"), testimg.ASCII(exif.TagModel, "Canon PowerShot G9 X")},
			[]testimg.Entry{testimg.ASCII(exif.TagDateTimeOriginal, wall), testimg.ASCII(exif.TagOffsetTimeOriginal, "+09:00")}))
	}

	scan := func() ([]*Group, *Clocks) {
		t.Helper()
		res, err := Scan(context.Background(), dir, ScanOptions{})
		if err != nil {
			t.Fatal(err)
		}
		groups := GroupPhotos(res.Photos)
		return groups, EstimateClocks(groups, ClockOptions{})
	}
	groups, clocks := scan()
	canon, phone := groups[0], groups[1]
	if p := phone.Photos[1]; p.Position == nil || p.PositionEstimated || p.Position.DistanceTo(Position{54.4036, 13.43}) > 1 {
		t.Fatalf("phone position = %v", p.Position)
	}
	track := clocks.Track()
	if track.Len() != 3 {
		t.Fatalf("track = %d", track.Len())
	}

	if _, err := clocks.PlanGeotag(clocks.Estimate(phone), phone.Photos[0], track, TrackOptions{}); !errors.Is(err, ErrHasPosition) {
		t.Errorf("measured position: %v", err)
	}
	var changes []*Change
	for i, want := range []Position{{54.4018, 13.43}, {54.4054, 13.43}} {
		ch, err := clocks.PlanGeotag(clocks.Estimate(canon), canon.Photos[i], track, TrackOptions{})
		if err != nil || !ch.Fix.Interpolated || ch.Fix.DistanceTo(want) > 1 || ch.Fields[xmp.GPSProcessingMethod] != GeotagMethod || ch.Fields[xmp.Make] != "Canon" {
			t.Fatalf("photo %d: %+v %v", i, ch, err)
		}
		changes = append(changes, ch)
	}
	if _, err := clocks.PlanGeotag(clocks.Estimate(canon), canon.Photos[2], track, TrackOptions{}); err == nil || err.Error() != "no located photo within 15m" {
		t.Errorf("out of reach: %v", err)
	}
	for _, ch := range changes {
		if _, err := ch.Write(false); err != nil {
			t.Fatal(err)
		}
	}

	// Estimates are recognised, left alone when unchanged and not evidence.
	groups, clocks = scan()
	canon = groups[0]
	if p := canon.Photos[0]; p.Position == nil || !p.PositionEstimated {
		t.Fatalf("estimated position not read back: %+v", p)
	}
	if clocks.Track().Len() != 3 {
		t.Error("estimates became evidence")
	}
	if _, err := clocks.PlanGeotag(clocks.Estimate(canon), canon.Photos[0], clocks.Track(), TrackOptions{}); !errors.Is(err, ErrUnchanged) {
		t.Errorf("second run: %v", err)
	}

	// Reset removes the estimate and keeps the rest of the sidecar.
	ch, err := PlanReset(canon.Photos[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ch.Write(false); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(canon.Photos[0].Sidecar)
	if f, _ := xmp.Read(data); f[xmp.GPSLatitude] != "" || f[xmp.GPSProcessingMethod] != "" || f[xmp.Model] != "Canon PowerShot G9 X" {
		t.Errorf("after reset: %v\n%s", f, data)
	}
}

func TestGeotagJump(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2018, 8, 28, 14, 0, 0, 0, time.UTC) // 16:00 in Bavaria
	// A phone standing still records network locations, one of them 22 km
	// off, and a camera on Japan time photographs right after that one.
	for i, lat := range []float64{47.555, 47.555, 47.755, 47.5552, 47.5552} {
		utc := start.Add(time.Duration(i*2) * time.Minute)
		mustWrite(t, filepath.Join(dir, fmt.Sprintf("IMG_%d.JPG", i)), testimg.JPEG(testimg.BuildTIFF(binary.LittleEndian,
			[]testimg.Entry{testimg.ASCII(exif.TagMake, "HTC"), testimg.ASCII(exif.TagModel, "HTC Desire 500"),
				testimg.GPSFix(binary.LittleEndian, utc.Format("2006:01:02"), utc.Hour(), utc.Minute(), 0, lat, 10.75, testimg.GPSQuality{Method: "NETWORK"})},
			[]testimg.Entry{testimg.ASCII(exif.TagDateTimeOriginal, utc.Add(2*time.Hour).Format("2006:01:02 15:04:05"))})))
	}
	wall := start.Add(5*time.Minute + 9*time.Hour).Format("2006:01:02 15:04:05")
	mustWrite(t, filepath.Join(dir, "CAN_1.JPG"), testimg.JPEG(testimg.BuildTIFF(binary.LittleEndian,
		[]testimg.Entry{testimg.ASCII(exif.TagMake, "Canon"), testimg.ASCII(exif.TagModel, "Canon PowerShot G9 X")},
		[]testimg.Entry{testimg.ASCII(exif.TagDateTimeOriginal, wall), testimg.ASCII(exif.TagOffsetTimeOriginal, "+09:00")})))

	scan := func() (canon, phone *Group, clocks *Clocks) {
		t.Helper()
		res, err := Scan(context.Background(), dir, ScanOptions{})
		if err != nil {
			t.Fatal(err)
		}
		groups := GroupPhotos(res.Photos)
		if len(groups) == 1 {
			return groups[0], nil, EstimateClocks(groups, ClockOptions{})
		}
		return groups[0], groups[1], EstimateClocks(groups, ClockOptions{})
	}
	canon, phone, clocks := scan()
	far, here := Position{47.755, 10.75}, Position{47.5551, 10.75}
	if p := phone.Photos[2]; p.Position == nil || !p.PositionCoarse || p.Position.DistanceTo(far) > 1 {
		t.Fatalf("jumping photo = %+v", p)
	}
	track := clocks.Track()
	if track.Len() != 5 || track.Jumps(TrackOptions{}) != 1 {
		t.Fatalf("track = %d, jumps = %d", track.Len(), track.Jumps(TrackOptions{}))
	}

	// The photos around the jump keep their location, the jump gets the one
	// between them, and the camera is placed by them, not by the jump.
	if _, err := clocks.PlanGeotag(clocks.Estimate(phone), phone.Photos[1], track, TrackOptions{}); !errors.Is(err, ErrHasPosition) {
		t.Errorf("neighbour: %v", err)
	}
	jump, err := clocks.PlanGeotag(clocks.Estimate(phone), phone.Photos[2], track, TrackOptions{})
	if err != nil || jump.Replaces == nil || jump.Replaces.DistanceTo(far) > 1 || !jump.Fix.Interpolated || jump.Fix.DistanceTo(here) > 1 ||
		jump.Fields[xmp.GPSProcessingMethod] != GeotagMethod || jump.Fields[xmp.Model] != "HTC Desire 500" {
		t.Fatalf("jump: %+v %v", jump, err)
	}
	cam, err := clocks.PlanGeotag(clocks.Estimate(canon), canon.Photos[0], track, TrackOptions{})
	if err != nil || cam.Replaces != nil || cam.Fix.DistanceTo(Position{47.5552, 10.75}) > 20 || baseName(cam.Fix.From) != "IMG_1.JPG" || baseName(cam.Fix.To) != "IMG_3.JPG" {
		t.Fatalf("camera: %+v %v", cam, err)
	}
	// A jump nothing else reaches keeps what the image says.
	_, err = clocks.PlanGeotag(clocks.Estimate(phone), phone.Photos[2], track, TrackOptions{MaxGap: 30 * time.Second, MaxBridge: 30 * time.Second})
	if !errors.Is(err, ErrHasPosition) || err.Error() != "has a location that jumps 22.2km away, and no located photo within 30s to replace it" {
		t.Errorf("jump out of reach: %v", err)
	}
	for _, ch := range []*Change{jump, cam} {
		if _, err := ch.Write(false); err != nil {
			t.Fatal(err)
		}
	}

	// The estimate hides the image's location; it is no evidence and stable.
	canon, phone, clocks = scan()
	if p := phone.Photos[2]; !p.PositionEstimated || p.PositionCoarse || p.Position.DistanceTo(here) > 1 {
		t.Fatalf("replaced location not read back: %+v", p)
	}
	track = clocks.Track()
	if track.Len() != 4 || track.Jumps(TrackOptions{}) != 0 {
		t.Errorf("track = %d, jumps = %d", track.Len(), track.Jumps(TrackOptions{}))
	}
	for _, c := range []struct {
		e *ClockEstimate
		p *Photo
	}{{clocks.Estimate(phone), phone.Photos[2]}, {clocks.Estimate(canon), canon.Photos[0]}} {
		if _, err := clocks.PlanGeotag(c.e, c.p, track, TrackOptions{}); !errors.Is(err, ErrUnchanged) {
			t.Errorf("second run, %s: %v", c.p.Path, err)
		}
	}

	// Reset brings the image's location back.
	ch, err := PlanReset(phone.Photos[2])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ch.Write(false); err != nil {
		t.Fatal(err)
	}
	_, phone, _ = scan()
	if p := phone.Photos[2]; p.PositionEstimated || !p.PositionCoarse || p.Position.DistanceTo(far) > 1 {
		t.Errorf("after reset: %+v", p)
	}

	// Without the phone nothing supports the camera's estimate any more: it
	// is reported, and withdrawn on request.
	for i := range 5 {
		if err := os.Remove(filepath.Join(dir, fmt.Sprintf("IMG_%d.JPG", i))); err != nil {
			t.Fatal(err)
		}
	}
	canon, _, clocks = scan()
	p := canon.Photos[0]
	if _, err := clocks.PlanGeotag(clocks.Estimate(canon), p, clocks.Track(), TrackOptions{}); !errors.Is(err, ErrStaleEstimate) {
		t.Fatalf("stale estimate: %v", err)
	}
	ch, err = PlanUngeotag(p)
	if err != nil || !ch.Withdrawn || ch.Fix != nil {
		t.Fatalf("ungeotag: %+v %v", ch, err)
	}
	if _, err := ch.Write(false); err != nil {
		t.Fatal(err)
	}
	canon, _, _ = scan()
	if p := canon.Photos[0]; p.Position != nil || p.Sidecar == "" || p.Model != "Canon PowerShot G9 X" {
		t.Errorf("after ungeotag: %+v", p)
	}
	if _, err := PlanUngeotag(canon.Photos[0]); err == nil {
		t.Error("nothing to remove should be an error")
	}
}
