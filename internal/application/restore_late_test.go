package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/oernster/ScreenState/internal/domain"
)

// FR-089: a window the profile does not name that arrives once a sign-in
// restore has said ready. Windows starts the sign-in entries one at a time, so
// the ones queued after this product start while its restore is running or
// after it has ended; PCPanel came up on top of the arrangement that way.

// lateArrival is an application the profile does not name, arriving late.
var lateArrival = aWindow(9, notepad, at(5))

// arrivingAfterwards answers the watch a finished restore keeps: the first wait
// brings the late window, the waits up to the last say the desktop changed and
// the last is Windows finishing its sign-in start-up together with the user's
// first key press. reached closes once the last wait is asked for, by which
// point every change before it has been acted on.
func arrivingAfterwards(desktop *fakeDesktop, waits int, reached chan struct{}) *fakeEvents {
	var seen int
	events := &fakeEvents{startup: make(chan struct{})}
	events.afterwards = func(context.Context) (Wake, error) {
		seen++
		if seen == 1 {
			arrive(desktop)
		}
		if seen < waits {
			return WakeChanged, nil
		}
		close(events.startup)
		close(reached)
		return WakeTouched, nil
	}
	return events
}

// arrive puts the late window on the desktop.
func arrive(desktop *fakeDesktop) {
	desktop.mutex.Lock()
	defer desktop.mutex.Unlock()
	desktop.windows = append(desktop.windows, lateArrival)
}

// scripted answers each wait after the restore from the steps given, in order;
// the last step answers every wait beyond it. reached closes as the last step
// is first asked for.
func scripted(reached chan struct{}, steps ...func(context.Context) (Wake, error)) *fakeEvents {
	var seen int
	return &fakeEvents{startup: make(chan struct{}), afterwards: func(ctx context.Context) (Wake, error) {
		seen++
		if seen == len(steps) {
			close(reached)
		}
		return steps[min(seen, len(steps))-1](ctx)
	}}
}

// lateRestore is a restore service whose watch after the restore is the one
// given, under the setting given, with the desk profile marked as the default.
func lateRestore(t *testing.T, desktop *fakeDesktop, log *fakeLog, events *fakeEvents,
	strangers *fakeStrangers) *RestoreService {
	clock := newFakeClock()
	events.clock = clock
	return NewRestoreService(desktop, newFakeProcesses(pigeonpost, notepad), &fakeLauncher{},
		newFakeStore(deskProfile(t).WithDefault(true)), clock, log, Policy{Ceiling: time.Minute},
		&fakeCeilings{}, screenst, strangers, &fakeSplash{}, events)
}

// signInWith runs the sign-in restore, failing the test where it did not run.
func signInWith(t *testing.T, service *RestoreService) {
	t.Helper()
	if _, marked, err := service.RestoreDefault(context.Background()); err != nil || !marked {
		t.Fatalf("restoring at sign-in: %v, marked %v", err, marked)
	}
}

// awaitReached waits for the watch to ask for its last wait.
func awaitReached(t *testing.T, reached chan struct{}) {
	t.Helper()
	select {
	case <-reached:
	case <-time.After(testPatience):
		t.Fatal("the watch after the restore never reached its last wait")
	}
}

func TestAWindowArrivingAfterASignInRestoreIsAskedToClose(t *testing.T) {
	t.Parallel()
	desktop := &fakeDesktop{displays: []Display{primaryDisplay}, windows: []Window{aWindow(1, pigeonpost, at(0))}}
	log := &fakeLog{}
	reached := make(chan struct{})
	service := lateRestore(t, desktop, log, arrivingAfterwards(desktop, 2, reached), &fakeStrangers{closing: true})

	signInWith(t, service)
	log.waitFor(t, "appeared once the desktop was ready to close: "+notepad.String())
	awaitReached(t, reached)
	if asked := desktop.closedCount(lateArrival.ID); asked != 1 {
		t.Fatalf("the late window was asked to close %d time(s)", asked)
	}
	if put := putAwayCalls(desktop, lateArrival.ID); len(put) != 0 {
		t.Errorf("a window that closed was minimised as well")
	}
}

func TestAWindowArrivingAfterASignInRestoreIsMinimisedWithClosingOff(t *testing.T) {
	t.Parallel()
	desktop := &fakeDesktop{displays: []Display{primaryDisplay}, windows: []Window{aWindow(1, pigeonpost, at(0))}}
	log := &fakeLog{}
	reached := make(chan struct{})
	service := lateRestore(t, desktop, log, arrivingAfterwards(desktop, 2, reached), &fakeStrangers{})

	signInWith(t, service)
	log.waitFor(t, "put away 1 window(s) that appeared once the desktop was ready")
	if asked := desktop.closedCount(lateArrival.ID); asked != 0 {
		t.Fatalf("a window was asked to close with the setting off")
	}
	if put := putAwayCalls(desktop, lateArrival.ID); len(put) != 1 {
		t.Fatalf("the late window was put away %d time(s)", len(put))
	}
}

// A refusal is asked once however often the desktop changes, then put away at
// the user's first key press, as FR-064 does for the windows it asks at once.
func TestALateWindowThatRefusesIsAskedOnceThenPutAway(t *testing.T) {
	t.Parallel()
	desktop := &fakeDesktop{
		displays: []Display{primaryDisplay},
		windows:  []Window{aWindow(1, pigeonpost, at(0))},
		refuses:  map[WindowID]bool{lateArrival.ID: true},
	}
	log := &fakeLog{}
	reached := make(chan struct{})
	service := lateRestore(t, desktop, log, arrivingAfterwards(desktop, 3, reached), &fakeStrangers{closing: true})

	signInWith(t, service)
	log.waitFor(t, "did not close, so they were put away")
	if asked := desktop.closedCount(lateArrival.ID); asked != 1 {
		t.Fatalf("the late window was asked to close %d time(s)", asked)
	}
	if put := putAwayCalls(desktop, lateArrival.ID); len(put) != 1 {
		t.Fatalf("the refusal was put away %d time(s)", len(put))
	}
}

// Measured 2026-12-07: PCPanel's window came a second after the user's first
// click, while Windows was still starting the sign-in applications. A click
// does not end the sweep; Windows saying it has finished does. The wait after
// the click sets no deadline: an event ends it, never a timer.
func TestAWindowArrivingAfterTheFirstClickIsStillPutAway(t *testing.T) {
	t.Parallel()
	desktop := &fakeDesktop{displays: []Display{primaryDisplay}, windows: []Window{aWindow(1, pigeonpost, at(0))}}
	log := &fakeLog{}
	reached := make(chan struct{})
	var events *fakeEvents
	events = scripted(reached,
		func(context.Context) (Wake, error) { return WakeTouched, nil },
		func(context.Context) (Wake, error) { arrive(desktop); return WakeChanged, nil },
		func(context.Context) (Wake, error) { close(events.startup); return WakeChanged, nil },
	)
	service := lateRestore(t, desktop, log, events, &fakeStrangers{})

	signInWith(t, service)
	log.waitFor(t, "put away 1 window(s) that appeared once the desktop was ready")
	if put := putAwayCalls(desktop, lateArrival.ID); len(put) != 1 {
		t.Fatalf("the late window was put away %d time(s)", len(put))
	}
	deadlines := events.deadlinesAfterwards()
	if len(deadlines) < 2 || !deadlines[1].IsZero() {
		t.Errorf("the wait after the click was given a deadline: %v", deadlines)
	}
}

// Once Windows has finished starting the sign-in applications, a window that
// appears is the user's own: it is left where it is.
func TestAWindowArrivingOnceWindowsHasFinishedStartingIsLeftAlone(t *testing.T) {
	t.Parallel()
	desktop := &fakeDesktop{displays: []Display{primaryDisplay}, windows: []Window{aWindow(1, pigeonpost, at(0))}}
	reached := make(chan struct{})
	var events *fakeEvents
	events = scripted(reached,
		func(context.Context) (Wake, error) { close(events.startup); return WakeChanged, nil },
		func(context.Context) (Wake, error) { arrive(desktop); return WakeChanged, nil },
		func(context.Context) (Wake, error) { return WakeTouched, nil },
	)
	service := lateRestore(t, desktop, &fakeLog{}, events, &fakeStrangers{closing: true})

	signInWith(t, service)
	awaitReached(t, reached)
	if asked := desktop.closedCount(lateArrival.ID); asked != 0 {
		t.Fatalf("a window that appeared after the start-up was asked to close")
	}
	if put := putAwayCalls(desktop, lateArrival.ID); len(put) != 0 {
		t.Fatalf("a window that appeared after the start-up was put away")
	}
}

// Windows finishing its start-up ends a wait nothing else would: no change, no
// key press. The refusal still there then is put away.
func TestWindowsFinishingItsStartupEndsAWaitAfterTheClick(t *testing.T) {
	t.Parallel()
	desktop := &fakeDesktop{
		displays: []Display{primaryDisplay},
		windows:  []Window{aWindow(1, pigeonpost, at(0))},
		refuses:  map[WindowID]bool{lateArrival.ID: true},
	}
	log := &fakeLog{}
	reached := make(chan struct{})
	var events *fakeEvents
	events = scripted(reached,
		func(context.Context) (Wake, error) { arrive(desktop); return WakeTouched, nil },
		func(ctx context.Context) (Wake, error) {
			close(events.startup)
			<-ctx.Done()
			return WakeDeadline, ctx.Err()
		},
	)
	service := lateRestore(t, desktop, log, events, &fakeStrangers{closing: true})

	signInWith(t, service)
	log.waitFor(t, "did not close, so they were put away")
	if put := putAwayCalls(desktop, lateArrival.ID); len(put) != 1 {
		t.Fatalf("the refusal was put away %d time(s)", len(put))
	}
}

// Where Windows' start-up cannot be heard, the sweep ends at the first key
// press or click (as it always could) and the log says why.
func TestAnUnheardStartupEndsTheSweepAtTheFirstClick(t *testing.T) {
	t.Parallel()
	desktop := &fakeDesktop{displays: []Display{primaryDisplay}, windows: []Window{aWindow(1, pigeonpost, at(0))}}
	log := &fakeLog{}
	reached := make(chan struct{})
	events := scripted(reached,
		func(context.Context) (Wake, error) { return WakeTouched, nil },
		func(context.Context) (Wake, error) { arrive(desktop); return WakeChanged, nil },
	)
	events.startupErr = errors.New("the event log is off")
	service := lateRestore(t, desktop, log, events, &fakeStrangers{})

	signInWith(t, service)
	log.waitFor(t, "sign-in start-up could not be heard")
	if waits := len(events.deadlinesAfterwards()); waits != 1 {
		t.Fatalf("the watch waited %d time(s) after the click with the start-up unheard", waits)
	}
}

// Apply leaves a late window alone: the windows that arrive then belong to the
// session the user is in the middle of (FR-064).
func TestApplyLeavesALateWindowAlone(t *testing.T) {
	t.Parallel()
	desktop := &fakeDesktop{displays: []Display{primaryDisplay}, windows: []Window{aWindow(1, pigeonpost, at(0))}}
	reached := make(chan struct{})
	service := lateRestore(t, desktop, &fakeLog{}, arrivingAfterwards(desktop, 2, reached), &fakeStrangers{closing: true})

	if _, err := service.Restore(context.Background(), deskProfile(t)); err != nil {
		t.Fatalf("restoring: %v", err)
	}
	awaitReached(t, reached)
	if asked := desktop.closedCount(lateArrival.ID); asked != 0 {
		t.Fatalf("Apply asked a late window to close")
	}
	if put := putAwayCalls(desktop, lateArrival.ID); len(put) != 0 {
		t.Fatalf("Apply put a late window away")
	}
}

// A sign-in restore the user cancels watches nothing afterwards, late windows
// included (FR-049): from Stop on, the desktop is the user's.
func TestACancelledSignInRestoreWatchesNothingAfterwards(t *testing.T) {
	t.Parallel()
	desktop := &fakeDesktop{displays: []Display{primaryDisplay}, windows: []Window{aWindow(1, pigeonpost, at(0))}}
	clock := newFakeClock()
	events := &fakeEvents{clock: clock}
	profile, _ := domain.NewProfile("Desk",
		domain.Entry{Application: pigeonpost, Running: true, Placements: []domain.Placement{onPrimary}},
		domain.Entry{Application: stellody, Running: true, Placements: []domain.Placement{onPrimary}})
	service := NewRestoreService(desktop, newFakeProcesses(pigeonpost, stellody), &fakeLauncher{},
		newFakeStore(profile.WithDefault(true)), clock, &fakeLog{}, Policy{Ceiling: time.Minute},
		&fakeCeilings{}, screenst, &fakeStrangers{closing: true}, &fakeSplash{}, events)
	// The first wait is where the user presses Stop, as the cancel test does.
	clock.onSleep = func(ctx context.Context, _ *fakeClock, count int) {
		if count == 1 {
			go service.Cancel()
			<-ctx.Done()
		}
	}

	if _, _, err := service.RestoreDefault(context.Background()); err != nil {
		t.Fatalf("a cancelled restore answered an error: %v", err)
	}
	events.mutex.Lock()
	watches := events.watches
	events.mutex.Unlock()
	if watches != 1 {
		t.Fatalf("%d watches were begun: a cancelled sign-in restore went on watching", watches)
	}
}

// A late window that cannot even be asked is named in the log and asked no
// more; a desktop that cannot be read is named too.
func TestALateWindowThatCannotBeAskedIsLogged(t *testing.T) {
	t.Parallel()
	desktop := &fakeDesktop{
		displays: []Display{primaryDisplay},
		windows:  []Window{aWindow(1, pigeonpost, at(0))},
		closeErr: map[WindowID]error{lateArrival.ID: errors.New("access is denied")},
	}
	log := &fakeLog{}
	reached := make(chan struct{})
	service := lateRestore(t, desktop, log, arrivingAfterwards(desktop, 3, reached), &fakeStrangers{closing: true})

	signInWith(t, service)
	log.waitFor(t, "could not be asked to close")
	awaitReached(t, reached)
	if put := putAwayCalls(desktop, lateArrival.ID); len(put) != 0 {
		t.Errorf("a window never asked was put away as a refusal")
	}
}

func TestAfterASignInRestoreUnreadableWindowsAreLogged(t *testing.T) {
	t.Parallel()
	desktop := &fakeDesktop{displays: []Display{primaryDisplay}, windows: []Window{aWindow(1, pigeonpost, at(0))}}
	log := &fakeLog{}
	reached := make(chan struct{})
	events := arrivingAfterwards(desktop, 2, reached)
	service := lateRestore(t, desktop, log, events, &fakeStrangers{closing: true})
	// The windows become unreadable once the restore has handed over, so the
	// restore itself runs as ever and the watch after it meets the failure.
	desktop.afterPlace = func(fake *fakeDesktop, _ WindowID) {
		fake.mutex.Lock()
		defer fake.mutex.Unlock()
		fake.windowsErr = errRefused
	}

	signInWith(t, service)
	log.waitFor(t, "could not be read to put away the windows that appeared")
}

// A setting that cannot be read takes the arm that asks nothing of anybody,
// as FR-064 does; the log says why.
func TestAfterASignInRestoreAnUnreadableSettingMinimises(t *testing.T) {
	t.Parallel()
	desktop := &fakeDesktop{displays: []Display{primaryDisplay}, windows: []Window{aWindow(1, pigeonpost, at(0))}}
	log := &fakeLog{}
	reached := make(chan struct{})
	service := lateRestore(t, desktop, log, arrivingAfterwards(desktop, 2, reached),
		&fakeStrangers{closing: true, readErr: errors.New("the settings file is unreadable")})

	signInWith(t, service)
	log.waitFor(t, "put away 1 window(s) that appeared once the desktop was ready")
	if asked := desktop.closedCount(lateArrival.ID); asked != 0 {
		t.Fatalf("a window was asked to close under a setting nobody could read")
	}
	if !log.saying("could not be read, so") {
		t.Error("the log does not say why it minimised")
	}
}
