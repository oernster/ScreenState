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
// the last is the user's first key press. reached closes once the last wait is
// asked for, by which point every change before it has been acted on.
func arrivingAfterwards(desktop *fakeDesktop, waits int, reached chan struct{}) *fakeEvents {
	var seen int
	return &fakeEvents{afterwards: func(context.Context) (Wake, error) {
		seen++
		if seen == 1 {
			desktop.mutex.Lock()
			desktop.windows = append(desktop.windows, lateArrival)
			desktop.mutex.Unlock()
		}
		if seen < waits {
			return WakeChanged, nil
		}
		close(reached)
		return WakeTouched, nil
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
