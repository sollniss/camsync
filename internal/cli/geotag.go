package cli

import (
	"errors"
	"fmt"
	"io"
	"math"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/sollniss/camsync"
	"github.com/sollniss/camsync/app"
)

func (rt *runtime) geotagCommand() *cobra.Command {
	var clock clockFlags
	var camera, maxGap, maxBridge, maxDistance, maxSpeed string
	var tracks []string
	var dryRun, verbose, prune bool
	cmd := &cobra.Command{
		Use:   "geotag [DIR]",
		Short: "Estimate locations for photos without one from photos and tracks close in time",
		Long: `Geotag gives photos without a location the location of photos taken at
about the same time that have one, usually from a phone, or of a GPS track
recorded with --gpx. It writes the position to the sidecar marked as
estimated (exif:GPSProcessingMethod "camsync"), so "reset" can remove it
again. Photos with a location of their own, from the image or a sidecar
written by another tool, are left alone unless it is a network location
that jumps (see below), and estimates are never used as evidence.

A photo between two located photos gets a position on the line between them,
by time, when both are within --max-gap (default 5m), or both within
--max-bridge (default 15m) and no more than 1 km apart: whoever photographed
the same square twice in a quarter of an hour was there in between.
Otherwise the nearest located photo within --max-gap is copied. Photos
further from any located photo are skipped. Track points count like located
photos, so a recorded track places photos to within seconds.

How far apart the two photos are bounds how far the true position can be
from the line between them; --max-distance refuses to interpolate beyond it
and copies the nearest photo instead.

Phones without a satellite fix record a network location, from cell towers
or Wi-Fi, which is usually close but can be kilometres off. One that jumps
away from the photos before and after it, further than 1 km and faster than
--max-speed (default 150 km/h), and back, is no evidence. Such a photo gets
an estimate itself, in place of the location in the image, which "reset"
brings back. Where a single hop is too fast nothing tells which end is
wrong, so no location is made up in between. Two satellite fixes are
believed at any speed, and so is a hop that took as long as a flight does.

An estimate of an earlier run that the evidence no longer reaches is
reported and kept: the run may just lack the tracks or settings of the
earlier one. --prune removes such estimates.

The moment of each photo comes from its camera's clock and clock zone, as
for "localize", so run "suggest" and "shift" first. A located photo's moment
is its GPS time, which does not depend on any clock.

Use --dry-run first. The table shows how far in time and space the estimates
reach; -v lists every photo with the photos its position comes from.`,
		Example: `  camsync geotag --dry-run ~/Photos/trip
  camsync geotag --gpx ~/Tracks/day1.gpx --gpx ~/Tracks/day2.gpx ~/Photos/trip
  camsync geotag --camera canon -v ~/Photos/trip
  camsync geotag --max-gap 2m --max-bridge 10m --max-distance 500m ~/Photos/trip
  camsync geotag --prune --dry-run ~/Photos/trip`,
		Args:              dirArgs,
		ValidArgsFunction: completeDirs,
		RunE: rt.runE(func(cmd *cobra.Command, args []string) error {
			settings, err := clock.settings()
			if err != nil {
				return err
			}
			c := app.GeotagCommand{Scope: rt.scope(args), ClockSettings: settings, Camera: camera, Tracks: tracks, Prune: prune, DryRun: dryRun}
			if err := parseDurations(durationFlag{"--max-gap", maxGap, &c.Track.MaxGap}, durationFlag{"--max-bridge", maxBridge, &c.Track.MaxBridge}); err != nil {
				return err
			}
			if maxDistance != "" {
				if c.Track.MaxDistance, err = camsync.ParseDistance(maxDistance); err != nil {
					return usage(err)
				}
				if c.Track.MaxDistance <= 0 {
					return usage(errors.New("--max-distance must be positive"))
				}
			}
			if maxSpeed != "" {
				if c.Track.MaxSpeed, err = camsync.ParseSpeed(maxSpeed); err != nil {
					return usage(err)
				}
				if c.Track.MaxSpeed <= 0 {
					return usage(errors.New("--max-speed must be positive"))
				}
			}
			out := cmd.OutOrStdout()
			h := app.GeotagHandler{}
			if verbose && !rt.json() {
				h.Progress = func(_ string, e app.Entry) { printEntry(out, e) }
			}
			res, err := h.Handle(cmd.Context(), c)
			if err != nil {
				return err
			}
			if rt.json() {
				err = writeJSON(out, geotagView(res))
			} else {
				err = printGeotag(out, res, verbose, shiftFlags(c.Scope))
			}
			if err != nil {
				return err
			}
			if res.Failed > 0 {
				return fmt.Errorf("%d photos could not be processed", res.Failed)
			}
			return nil
		}),
	}
	clock.register(cmd)
	f := cmd.Flags()
	f.StringVarP(&camera, "camera", "c", "", `only geotag this camera, as printed by "list" (all cameras still provide evidence)`)
	f.StringVar(&maxGap, "max-gap", "", "how far in time a located photo reaches on its own (default 5m)")
	f.StringVar(&maxBridge, "max-bridge", "", "how far apart in time two nearby located photos may be to place a photo between them (default 15m)")
	f.StringVar(&maxDistance, "max-distance", "", "how far apart in space two located photos may be to place a photo between them, e.g. 500m or 2km (default: no limit)")
	f.StringVar(&maxSpeed, "max-speed", "", "how fast, in km/h, the photos around a network location may make its device seem before it is doubted (default 150)")
	f.BoolVar(&prune, "prune", false, "remove earlier estimates that the evidence no longer supports")
	f.StringArrayVar(&tracks, "gpx", nil, "GPS track file whose points serve as evidence; repeat for several")
	f.BoolVarP(&dryRun, "dry-run", "n", false, "report what would change without writing anything")
	f.BoolVarP(&verbose, "verbose", "v", false, "also list every photo")
	registerCompletions(cmd, map[string]cobra.CompletionFunc{"camera": completeCamera, "max-gap": noFileComp, "max-bridge": noFileComp, "max-distance": noFileComp, "max-speed": noFileComp})
	return cmd
}

type geotaggedCameraView struct {
	Camera       string         `json:"camera"`
	ClockZone    *clockZoneView `json:"clockZone"`
	Located      int            `json:"located"`
	Interpolated int            `json:"interpolated"`
	MedianGap    string         `json:"medianGap"`
	MaxGap       string         `json:"maxGap"`
	MaxDistance  float64        `json:"maxDistance"` // metres
	Replaced     int            `json:"replaced"`
	Removed      int            `json:"removed"`
	Stale        int            `json:"stale"`
	Written      int            `json:"written"`
	Created      int            `json:"created"`
	Skipped      int            `json:"skipped"`
	Failed       int            `json:"failed"`
	Entries      []entryView    `json:"entries"`
}

type geotagJSON struct {
	DryRun        bool                  `json:"dryRun"`
	Evidence      int                   `json:"evidence"`
	Jumps         int                   `json:"jumps"` // located photos that are no evidence: their location jumps
	TrackPoints   int                   `json:"trackPoints"`
	Cameras       []geotaggedCameraView `json:"cameras"`
	Written       int                   `json:"written"`
	Created       int                   `json:"created"`
	Replaced      int                   `json:"replaced"` // jumping locations an estimate took the place of
	Removed       int                   `json:"removed"`  // estimates no longer supported, taken out
	Skipped       int                   `json:"skipped"`
	Unchanged     int                   `json:"unchanged"`
	Located       int                   `json:"located"`
	Stale         int                   `json:"stale"` // estimates no longer supported, left in place
	Failed        int                   `json:"failed"`
	ClockWarnings []clockWarningView    `json:"clockWarnings"`
}

func geotagView(res *app.GeotagResult) geotagJSON {
	v := geotagJSON{
		DryRun: res.DryRun, Evidence: res.Evidence, Jumps: res.Jumps, TrackPoints: res.TrackPoints, Cameras: []geotaggedCameraView{},
		Written: res.Written, Created: res.Created, Replaced: res.Replaced, Removed: res.Removed,
		Skipped: res.Skipped, Unchanged: res.Unchanged, Located: res.Located, Stale: res.Stale, Failed: res.Failed,
		ClockWarnings: clockWarningsJSON(res.ClockWarnings),
	}
	for _, c := range res.Cameras {
		cv := geotaggedCameraView{
			Camera: c.Camera, ClockZone: clockZoneJSON(c.ClockZone), Located: c.Located, Interpolated: c.Interpolated,
			MedianGap: camsync.FormatSpan(c.MedianGap), MaxGap: camsync.FormatSpan(c.MaxGap), MaxDistance: math.Round(c.MaxDistance),
			Replaced: c.Replaced, Removed: c.Removed, Stale: c.Stale,
			Written: c.Written, Created: c.Created, Skipped: c.Skipped, Failed: c.Failed, Entries: []entryView{},
		}
		for _, e := range c.Entries {
			cv.Entries = append(cv.Entries, entryJSON(e))
		}
		v.Cameras = append(v.Cameras, cv)
	}
	return v
}

// printGeotag renders one row per camera, what happened beyond plain
// estimates and why photos were skipped unless verbose already listed it, a
// summary and the clocks that should have been shifted first, with
// shiftArgs appended to the commands for that.
func printGeotag(w io.Writer, res *app.GeotagResult, verbose bool, shiftArgs []string) error {
	if verbose {
		fmt.Fprintln(w)
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "CAMERA\tFILES\tLOCATED\tWRITTEN\tINTERPOLATED\tSKIPPED\tMEDIAN GAP\tMAX GAP\tMAX DIST")
	for _, c := range res.Cameras {
		median, maxGap, maxDist := "-", "-", "-"
		if c.Written > c.Removed {
			median, maxGap = camsync.FormatSpan(c.MedianGap), camsync.FormatSpan(c.MaxGap)
		}
		if c.Interpolated > 0 {
			maxDist = camsync.FormatDistance(c.MaxDistance)
		}
		fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\t%s\t%s\t%s\n", c.Camera, len(c.Entries), c.Located, c.Written, c.Interpolated, c.Skipped, median, maxGap, maxDist)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if !verbose {
		for _, c := range res.Cameras {
			if c.Replaced > 0 {
				fmt.Fprintf(w, "%s: %d has a location that jumps, replaced by an estimate\n", c.Camera, c.Replaced)
			}
			if c.Removed > 0 {
				fmt.Fprintf(w, "%s: %d estimate no longer supported, removed\n", c.Camera, c.Removed)
			}
			printSkipReasons(w, c.ChangeResult)
		}
	}
	prefix := ""
	if res.DryRun {
		prefix = "dry run: "
	}
	evidence := fmt.Sprintf("%d located photos", res.Evidence)
	if res.Jumps > 0 {
		evidence += fmt.Sprintf(" (%d left out, their location jumps)", res.Jumps)
	}
	if res.TrackPoints > 0 {
		evidence += fmt.Sprintf(" and %d track points", res.TrackPoints)
	}
	stale := ""
	if res.Stale > 0 {
		stale = fmt.Sprintf(", %d no longer supported", res.Stale)
	}
	_, err := fmt.Fprintf(w, "\n%s%d sidecars written (%d new), %d skipped (%d located, %d already geotagged%s), %d failed; positions from %s\n",
		prefix, res.Written, res.Created, res.Skipped, res.Located, res.Unchanged, stale, res.Failed, evidence)
	printClockWarnings(w, res.ClockWarnings, shiftArgs)
	return err
}
