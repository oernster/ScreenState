package application

import (
	"context"
	"fmt"
	"time"

	"github.com/oernster/ScreenState/internal/domain"
)

// A restore acts on events, never on a wait (FR-079).
//
// It reads the desktop when Windows says something changed and at no other
// time. Where it needs to know that something will not happen (an application
// asked for a window shows none, a window asked to close stays open) the user's
// first key press or mouse click is the event that says so: they have taken
// the desktop over. The ceiling bounds a restore nobody touches; it is one of
// two timers, the other being the flash series FR-080 waits out before the
// taskbar buttons are rebuilt. After a sign-in restore, Windows saying it has
// finished starting the sign-in applications is one more event (FR-089); the
// windows that arrive until then wait on events alone.

// waiting is what a restore waits on: the watch, the ceiling and whether the
// user has taken over yet.
type waiting struct {
	watch    DesktopWatch
	deadline time.Time
	// ceiling is the span the deadline was set from, kept for the words that
	// name it when it passes.
	ceiling time.Duration
	touched bool
}

// deadlineOnly is the watch a restore falls back on where the desktop cannot be
// watched at all. It has no events to give, so it waits for the ceiling: the
// restore reads the desktop once, then once more when the ceiling passes.
type deadlineOnly struct {
	clock Clock
}

// Next waits for the deadline. With none it waits for the context to end, the
// one event it can hear.
func (watch deadlineOnly) Next(ctx context.Context, deadline time.Time) (Wake, error) {
	if deadline.IsZero() {
		<-ctx.Done()
		return WakeDeadline, ctx.Err()
	}
	if err := watch.clock.Sleep(ctx, deadline.Sub(watch.clock.Now())); err != nil {
		return WakeDeadline, err
	}
	return WakeDeadline, nil
}

// Flashing answers nothing: without a watch no flash is heard.
func (deadlineOnly) Flashing() []WindowID { return nil }

// Touched answers false: without a watch no key press or click is heard.
func (deadlineOnly) Touched() bool { return false }

// watchDesktop begins watching for the restore. A watch that cannot be begun is
// said in the log and the report rather than ending the restore, which can
// still place every window already open.
func (service *RestoreService) watchDesktop(ctx context.Context, report *Report) DesktopWatch {
	watch, err := service.events.Watch(ctx)
	if err == nil {
		return watch
	}
	message := fmt.Sprintf("the desktop could not be watched, so windows that appear later"+
		" wait for the ceiling: %v", err)
	service.log.Step(message)
	report.Note("%s", message)
	return deadlineOnly{clock: service.clock}
}

// await waits for the next event, noting when the user takes over.
func (service *RestoreService) await(ctx context.Context, state *restoreState) error {
	wake, err := state.waiting.watch.Next(ctx, state.waiting.deadline)
	if err != nil {
		return err
	}
	if wake == WakeTouched && !state.waiting.touched {
		state.waiting.touched = true
		service.log.Step("a key press or click took the desktop over")
	}
	return nil
}

// waitedOut ends the wait for every entry still outstanding once nothing more
// can be learnt by waiting: the ceiling has passed or the user has taken over.
// It reports whether it did.
func (service *RestoreService) waitedOut(state *restoreState) bool {
	if !state.hasPending() {
		return false
	}
	if !service.clock.Now().Before(state.waiting.deadline) {
		state.abandonPending(state.waiting.ceiling)
		service.log.Step("the ceiling passed with entries outstanding")
		return true
	}
	if state.waiting.touched {
		state.abandonTouched()
		service.log.Step("the desktop was taken over with entries outstanding")
		return true
	}
	return false
}

// givenUp reports whether waiting is over: the user has taken over or the
// ceiling has passed.
func (service *RestoreService) givenUp(state *restoreState) bool {
	return state.waiting.touched || !service.clock.Now().Before(state.waiting.deadline)
}

// whyGivenUp says which of the two ended the waiting, for the log.
func (service *RestoreService) whyGivenUp(state *restoreState) string {
	if state.waiting.touched {
		return "a key press or click took the desktop over"
	}
	return "the ceiling passed"
}

// keepWatching carries on FR-033's watch of the windows a restore placed after
// the restore itself has ended, so a window that moves itself once the splash
// says ready is still put back; that part stops at the user's first key press
// or click or at the ceiling. After a sign-in restore it also puts away the
// windows the profile does not name that arrive until Windows has finished
// starting the sign-in applications (FR-089). Both stop when a newer restore
// begins.
//
// It is a watch of its own, begun as the restore's ends; whether the restore's
// watch heard the user take over is carried across.
//
// What it does goes to the log, never to the report, which the restore has
// already handed over for reading: writing to it now would race whoever reads
// it.
func (service *RestoreService) keepWatching(
	ctx context.Context,
	profile domain.Profile,
	state *restoreState,
	why trigger,
) {
	if why != atSignIn && (len(state.placed) == 0 || service.givenUp(state)) {
		return
	}
	watchCtx, stop := context.WithCancel(ctx)
	watch, err := service.events.Watch(watchCtx)
	if err != nil {
		stop()
		service.log.Step(fmt.Sprintf("the placed windows could not be watched after the restore: %v", err))
		return
	}
	service.mutex.Lock()
	service.stopWatching = stop
	service.mutex.Unlock()
	ctx = watchCtx

	scratch := NewReport(state.report.Profile, service.clock.Now())
	tail := &restoreState{
		report: scratch,
		placed: snapshotPlaced(state.placed),
		waiting: waiting{watch: watch, deadline: state.waiting.deadline, ceiling: state.waiting.ceiling,
			touched: state.waiting.touched},
	}
	for _, placed := range tail.placed {
		scratch.Track(placed.application)
	}
	late := service.lateStrangersFor(ctx, profile, why, scratch)
	go func() {
		defer stop()
		defer func() {
			if recovered := recover(); recovered != nil {
				service.log.Step(fmt.Sprintf("watching the placed windows failed unexpectedly: %v", recovered))
			}
		}()
		// Once before the first wait: a window that arrived while the restore
		// waited out the flashing (FR-080) has already been and gone as an
		// event.
		if late.sweeping(service.givenUp(tail)) {
			service.putAwayLate(ctx, late, scratch)
		}
		for {
			placing := len(tail.placed) > 0 && !service.givenUp(tail)
			sweeping := late.sweeping(service.givenUp(tail))
			if !placing && !sweeping {
				break
			}
			if err := service.awaitAfterwards(ctx, tail, late, placing, sweeping); err != nil {
				break
			}
			if placing {
				service.recheck(ctx, tail)
			}
			if sweeping {
				service.putAwayLate(ctx, late, scratch)
			}
		}
		// A newer restore ending this watch takes the desktop over from it, so
		// nothing is put away behind that restore's back.
		if ctx.Err() == nil {
			service.settleLate(ctx, late, scratch)
		}
		service.logAfterwards(scratch)
	}()
}

// awaitAfterwards waits for the next event after a restore. While the placed
// windows are still watched the ceiling bounds the wait; once only late windows
// are, it has no deadline, so an event ends it and nothing else: a change, the
// user taking over or Windows finishing its sign-in start-up (FR-089).
func (service *RestoreService) awaitAfterwards(
	ctx context.Context,
	tail *restoreState,
	late *lateStrangers,
	placing, sweeping bool,
) error {
	deadline := tail.waiting.deadline
	if !placing && late.heard() {
		deadline = time.Time{}
	}
	waitCtx, endWait := context.WithCancel(ctx)
	defer endWait()
	if sweeping && late.heard() {
		go func() {
			select {
			case <-late.startup:
				endWait()
			case <-waitCtx.Done():
			}
		}()
	}
	wake, err := tail.waiting.watch.Next(waitCtx, deadline)
	if err != nil {
		// The wait ended by Windows finishing its start-up is an answer, not a
		// fault; the context ending is the watch being stopped.
		return ctx.Err()
	}
	if wake == WakeTouched && !tail.waiting.touched {
		tail.waiting.touched = true
		service.log.Step("a key press or click took the desktop over")
	}
	return nil
}

// logAfterwards writes what the watch after a restore did: every note and every
// real failure. Every placed window is tracked on the scratch report so a
// recheck can write to it, which leaves the ones nothing happened to at the
// reason every entry starts with; those are not news.
func (service *RestoreService) logAfterwards(scratch *Report) {
	for _, note := range scratch.Notes {
		service.log.Step("after the restore, " + note)
	}
	for _, entry := range scratch.Entries() {
		for _, note := range entry.Notes {
			service.log.Step(fmt.Sprintf("after the restore, %s %s", entry.Application, note))
		}
		if entry.Reason != "" && entry.Reason != notReached {
			service.log.Step(fmt.Sprintf("after the restore, %s: %s", entry.Application, entry.Reason))
		}
	}
}

// stopKeepingWatch ends the watch a finished restore left running, if one is.
func (service *RestoreService) stopKeepingWatch() {
	service.mutex.Lock()
	stop := service.stopWatching
	service.stopWatching = nil
	service.mutex.Unlock()
	if stop != nil {
		stop()
	}
}
