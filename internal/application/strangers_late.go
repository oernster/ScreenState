package application

import (
	"context"
	"strings"

	"github.com/oernster/ScreenState/internal/domain"
)

// lateUnreadable says the desktop could not be read for the windows that
// arrived late, wherever that reading is taken.
const lateUnreadable = "the windows could not be read to put away the windows that appeared" +
	" once the desktop was ready: %v"

// lateStrangers is what the watch after a sign-in restore needs to put away the
// windows that arrive once the restore has said ready (FR-089).
//
// Windows starts the sign-in entries one at a time, each once the last has
// finished starting, so the applications queued after this product start while
// its restore runs or after it has ended: measured 2026-12-07, PCPanel started
// last of sixteen, eight seconds after the restore said ready; it came up on
// top of the arrangement. putTheRestAway sweeps once, so it never sees them.
//
// It acts for the sign-in restore alone, as closing does (FR-064): after Apply
// a window that appears belongs to the session the user is working in.
//
// It ends when Windows says it has finished starting the sign-in applications,
// not at the user's first key press or click: measured 2026-12-07, PCPanel's
// window came a second after the first click, while Windows was still starting
// it. Where that cannot be heard it ends at the first key press or click.
type lateStrangers struct {
	// active is false for every restore but the sign-in one, which leaves the
	// watch doing what FR-033 asks and nothing more.
	active  bool
	profile domain.Profile
	// startup closes once Windows has finished its sign-in start-up; nil where
	// that cannot be heard.
	startup <-chan struct{}
	// closing is the setting FR-064 reads, read once as the watch begins.
	closing bool
	// seen holds every window already dealt with, so none is asked twice: an
	// application answering a close with a prompt would otherwise be asked
	// again at every change of the desktop.
	seen map[WindowID]struct{}
	// asked holds the windows asked to close, put away when the watch ends
	// where they are still there.
	asked map[WindowID]struct{}
}

// lateStrangersFor answers what the watch after this restore does with late
// windows. A setting that cannot be read means minimising, the arm that asks
// nothing of anybody, as it does for the sweep (closeWanted); the report says
// why, since it is the watch's own scratch report and reaches the log.
func (service *RestoreService) lateStrangersFor(
	ctx context.Context,
	profile domain.Profile,
	why trigger,
	report *Report,
) *lateStrangers {
	late := &lateStrangers{
		active:  why == atSignIn,
		profile: profile,
		seen:    make(map[WindowID]struct{}),
		asked:   make(map[WindowID]struct{}),
	}
	if !late.active {
		return late
	}
	startup, err := service.events.SignInStartup(ctx)
	if err != nil {
		report.Note("Windows' sign-in start-up could not be heard, so the windows that appear"+
			" once the desktop is ready are put away until the first key press or click: %v", err)
	} else {
		late.startup = startup
	}
	closing, err := service.strangers.CloseStrangers()
	if err != nil {
		report.Note("the setting for windows this profile does not name could not be read,"+
			" so the windows that appear once the desktop is ready are minimised: %v", err)
		return late
	}
	late.closing = closing
	return late
}

// heard reports whether the end of Windows' sign-in start-up can be heard.
func (late *lateStrangers) heard() bool { return late.startup != nil }

// startupOver reports whether Windows has said its sign-in start-up is over.
func (late *lateStrangers) startupOver() bool {
	select {
	case <-late.startup:
		return true
	default:
		return false
	}
}

// sweeping reports whether late windows are still to be put away: for a sign-in
// restore, until Windows has finished starting the sign-in applications; where
// that cannot be heard, until the user takes the desktop over.
func (late *lateStrangers) sweeping(takenOver bool) bool {
	if !late.active {
		return false
	}
	if late.heard() {
		return !late.startupOver()
	}
	return !takenOver
}

// putAwayLate puts away every window the profile does not name that has not
// been dealt with yet: asked to close where the setting says so, else
// minimised (FR-089).
func (service *RestoreService) putAwayLate(ctx context.Context, late *lateStrangers, report *Report) {
	windows, err := service.desktop.Windows(ctx)
	if err != nil {
		report.Note(lateUnreadable, err)
		return
	}
	var fresh []Window
	for _, window := range windows {
		if _, dealt := late.seen[window.ID]; dealt || !service.isStranger(late.profile, window) {
			continue
		}
		late.seen[window.ID] = struct{}{}
		fresh = append(fresh, window)
	}
	if len(fresh) == 0 {
		return
	}
	if !late.closing {
		if put := service.minimiseStrangers(ctx, late.profile, fresh, report); len(put) > 0 {
			report.Note("put away %d window(s) that appeared once the desktop was ready: %s",
				len(put), strings.Join(put, ", "))
		}
		return
	}
	var asked []string
	for _, window := range fresh {
		if err := service.desktop.Close(ctx, window.ID); err != nil {
			report.Note("%s could not be asked to close: %v", describeWindow(window), err)
			continue
		}
		late.asked[window.ID] = struct{}{}
		asked = append(asked, describeWindow(window))
	}
	if len(asked) > 0 {
		report.Note("asked %d window(s) that appeared once the desktop was ready to close: %s",
			len(asked), strings.Join(asked, ", "))
	}
}

// settleLate minimises the late windows asked to close that are still there
// as the watch ends: a window that has not gone by the time Windows has
// finished starting everything is not going (FR-064, FR-089).
func (service *RestoreService) settleLate(ctx context.Context, late *lateStrangers, report *Report) {
	if len(late.asked) == 0 {
		return
	}
	windows, err := service.desktop.Windows(ctx)
	if err != nil {
		report.Note(lateUnreadable, err)
		return
	}
	var held []Window
	for _, window := range windows {
		if _, asked := late.asked[window.ID]; asked {
			held = append(held, window)
		}
	}
	if put := service.minimiseStrangers(ctx, late.profile, held, report); len(put) > 0 {
		report.Note("%d window(s) that appeared once the desktop was ready did not close,"+
			" so they were put away instead: %s", len(put), strings.Join(put, ", "))
	}
}
