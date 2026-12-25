package app

import (
	"context"
	"errors"
	"time"

	"github.com/sollniss/camsync"
)

// ShiftCommand moves the timestamps of one camera's photos.
type ShiftCommand struct {
	Scope
	Camera string        // as printed by list: exact name, row number or unique substring
	By     time.Duration // wall-clock amount to add; may be zero when Zone is set
	Zone   string        // zone to stamp on the written dates: an offset or a name, any form LoadZone accepts
	DryRun bool
}

// Validate reports whether the command can be executed. A failure is a
// *ValidationError.
func (c ShiftCommand) Validate() error { return invalid(c.check()) }

func (c ShiftCommand) check() error {
	if err := c.validate(); err != nil {
		return err
	}
	if c.Camera == "" {
		return errors.New("camera is required")
	}
	if c.By == 0 && c.Zone == "" {
		return errors.New("a shift amount or a zone is required")
	}
	if c.Zone != "" {
		if _, err := camsync.LoadZone(c.Zone); err != nil {
			return err
		}
	}
	return nil
}

// ResetCommand restores the timestamps recorded in the image files.
type ResetCommand struct {
	Scope
	Camera string
	DryRun bool
}

// Validate reports whether the command can be executed. A failure is a
// *ValidationError.
func (c ResetCommand) Validate() error { return invalid(c.check()) }

func (c ResetCommand) check() error {
	if err := c.validate(); err != nil {
		return err
	}
	if c.Camera == "" {
		return errors.New("camera is required")
	}
	return nil
}

// Action is what happened to one photo.
type Action string

// The actions apply reports for a photo.
const (
	ActionCreate Action = "create" // a new sidecar was written
	ActionUpdate Action = "update" // an existing sidecar was rewritten
	ActionSkip   Action = "skip"   // nothing to do; Reason explains
	ActionFail   Action = "fail"   // the sidecar could not be written; Reason explains
)

// Entry is the outcome for one photo.
type Entry struct {
	Path   string
	Action Action
	Before *camsync.Stamp // effective timestamp before the change
	After  *camsync.Stamp // timestamp written; nil when skipped, failed or not changed
	Fix    *camsync.Fix   // position written by geotag
	// Replaces is the photo's own location that Fix takes the place of, a
	// network location that jumps; Removed reports that geotag took an
	// estimate it no longer supports out of the sidecar.
	Replaces *camsync.Position
	Removed  bool
	Sidecar  string // sidecar written, or that would be written
	Reason   string // why the photo was skipped or failed
	Err      error  // the error behind Reason, for errors.Is
}

// ChangeResult is the outcome of a ShiftCommand or ResetCommand.
type ChangeResult struct {
	Camera  string // resolved camera name
	By      time.Duration
	Zone    string // normalised zone: an offset or a zone name, "" if none was requested
	DryRun  bool
	Entries []Entry
	Written int // sidecars written (created + updated)
	Created int
	Skipped int
	Failed  int
}

// ShiftHandler executes ShiftCommand. Progress, if set, is called after
// every photo.
type ShiftHandler struct {
	Progress func(Entry)
}

// Handle plans and writes the shift for every photo of the camera. Photos
// that cannot be shifted are skipped and reported, not treated as errors;
// check ChangeResult.Failed for write failures. The error is only non-nil
// when nothing could be done at all or the context was cancelled, in which
// case the partial result is returned alongside it.
func (h ShiftHandler) Handle(ctx context.Context, cmd ShiftCommand) (*ChangeResult, error) {
	if err := cmd.Validate(); err != nil {
		return nil, err
	}
	shift := camsync.Shift{By: cmd.By}
	if cmd.Zone != "" {
		shift.Zone, _ = camsync.LoadZone(cmd.Zone) // validated above
	}
	plan := func(p *camsync.Photo) (*camsync.Change, error) { return camsync.PlanShift(p, shift) }
	res, err := apply(ctx, cmd.Scope, cmd.Camera, cmd.DryRun, plan, h.Progress)
	if res != nil {
		res.By, res.Zone = cmd.By, shift.Zone.String()
	}
	return res, err
}

// ResetHandler executes ResetCommand. See ShiftHandler for the semantics.
type ResetHandler struct {
	Progress func(Entry)
}

// Handle restores the file timestamps for every photo of the camera.
func (h ResetHandler) Handle(ctx context.Context, cmd ResetCommand) (*ChangeResult, error) {
	if err := cmd.Validate(); err != nil {
		return nil, err
	}
	return apply(ctx, cmd.Scope, cmd.Camera, cmd.DryRun, camsync.PlanReset, h.Progress)
}

func apply(
	ctx context.Context,
	scope Scope,
	camera string,
	dryRun bool,
	plan func(*camsync.Photo) (*camsync.Change, error),
	progress func(Entry),
) (*ChangeResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	res, err := scope.scan(ctx)
	if err != nil {
		return nil, err
	}
	g, err := camsync.SelectGroup(camsync.GroupPhotos(res.Photos), camera)
	if err != nil {
		return nil, invalid(err) // the camera value did not select one group
	}
	out := &ChangeResult{Camera: g.Camera, DryRun: dryRun}
	return out, out.run(ctx, g.Photos, plan, progress)
}

// run plans and writes the change for every photo, recording the outcome.
// It stops with ctx.Err() when the context is cancelled.
func (out *ChangeResult) run(
	ctx context.Context,
	photos []*camsync.Photo,
	plan func(*camsync.Photo) (*camsync.Change, error),
	progress func(Entry),
) error {
	for _, p := range photos {
		if err := ctx.Err(); err != nil {
			return err
		}
		e := Entry{Path: p.Path, Before: p.Original, Sidecar: p.SidecarTarget}
		ch, err := plan(p)
		if err != nil {
			e.Action, e.Reason, e.Err = ActionSkip, err.Error(), err
			out.Skipped++
		} else if created, err := ch.Write(out.DryRun); err != nil {
			e.Action, e.Reason, e.Err = ActionFail, err.Error(), err
			out.Failed++
		} else {
			e.Action = ActionUpdate
			if created {
				e.Action = ActionCreate
				out.Created++
			}
			if !ch.NewOriginal.T.IsZero() {
				after := ch.NewOriginal
				e.After = &after
			}
			e.Fix, e.Replaces, e.Removed = ch.Fix, ch.Replaces, ch.Withdrawn
			out.Written++
		}
		out.Entries = append(out.Entries, e)
		if progress != nil {
			progress(e)
		}
	}
	return nil
}

// Totals sums the outcomes of a command over its cameras.
type Totals struct {
	Written   int
	Created   int
	Skipped   int
	Unchanged int // photos that needed no change, counted in Skipped
	Failed    int
}

// runCameras plans and writes a change for every photo of every camera,
// adding the outcomes to t and handing each camera's result to done before
// moving on. It stops with ctx.Err() when the context is cancelled, after
// done saw the partial result of the camera under way.
func (t *Totals) runCameras(
	ctx context.Context,
	cameras []*camsync.ClockEstimate,
	dryRun bool,
	plan func(e *camsync.ClockEstimate, p *camsync.Photo) (*camsync.Change, error),
	progress func(camera string, e Entry),
	done func(e *camsync.ClockEstimate, cam ChangeResult),
) error {
	for _, est := range cameras {
		cam := ChangeResult{Camera: est.Group.Camera, DryRun: dryRun}
		var report func(Entry)
		if progress != nil {
			report = func(e Entry) { progress(cam.Camera, e) }
		}
		err := cam.run(ctx, est.Group.Photos, func(p *camsync.Photo) (*camsync.Change, error) { return plan(est, p) }, report)
		for _, e := range cam.Entries {
			if errors.Is(e.Err, camsync.ErrUnchanged) {
				t.Unchanged++
			}
		}
		t.Written += cam.Written
		t.Created += cam.Created
		t.Skipped += cam.Skipped
		t.Failed += cam.Failed
		done(est, cam)
		if err != nil {
			return err
		}
	}
	return nil
}
