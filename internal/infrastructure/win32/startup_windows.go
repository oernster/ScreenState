//go:build windows

package win32

import (
	"context"
	"fmt"
	"os"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Hearing Windows finish starting the sign-in applications (FR-089).
//
// Explorer starts them one at a time and writes each step to the Shell-Core
// event log. Measured on every sign-in the log held, 2026-11-27 to 2026-12-07:
// the shell's own Explorer enumerates the machine's Run key, then the user's
// Run key, then the packaged applications' start-up tasks, then RunOnce; it
// writes event 9706 for RunOnce as its last step. On 2026-12-07 that came at
// 16:16:15.644; PCPanel, last in the user's Run key, had shown its window at
// 16:16:09.933. A 32-bit Run key enumerated afterwards by another process is
// not waited for.
//
// The query names the shell's process, which at sign-in is the process that
// started this one: an earlier RunOnce written by anything else in the same
// session is not the end of this one. Reading from the oldest record means a
// finish written before the subscription began is still heard. The shell's
// process ending is heard too, since a shell that has gone will write nothing.
// Both are callbacks Windows makes; nothing here waits on a clock.

var (
	wevtapi              = windows.NewLazySystemDLL("wevtapi.dll")
	pEvtSubscribe        = wevtapi.NewProc("EvtSubscribe")
	pEvtClose            = wevtapi.NewProc("EvtClose")
	pGetShellWindow      = user32.NewProc("GetShellWindow")
	pRegisterWaitForOne  = kernel32.NewProc("RegisterWaitForSingleObject")
	pUnregisterWaitEx    = kernel32.NewProc("UnregisterWaitEx")
	startupEventCallback = windows.NewCallback(onStartupEvent)
	shellGoneCallback    = windows.NewCallback(onShellGone)
	startupsLock         sync.Mutex
	startups             = map[uintptr]*startupListen{}
	lastStartup          uintptr
)

// The channel, the event and the flags the subscription uses.
const (
	shellCoreChannel  = "Microsoft-Windows-Shell-Core/Operational"
	enumerationEnded  = 9706 // "Finished enumeration of commands for registry key"
	runOnceKey        = `Software\Microsoft\Windows\CurrentVersion\RunOnce`
	fromOldestRecord  = 2           // EvtSubscribeStartAtOldestRecord
	noTimeout         = 0xFFFFFFFF  // INFINITE: the wait ends on the process alone
	executeOnlyOnce   = 0x00000008  // WT_EXECUTEONLYONCE
	callbacksFinished = ^uintptr(0) // INVALID_HANDLE_VALUE: unregistering waits for any callback
)

// startupListen is one listener, closed once by whichever is heard first.
type startupListen struct {
	finished chan struct{}
	once     sync.Once
}

// finish closes the listener's channel, once.
func (listen *startupListen) finish() {
	listen.once.Do(func() { close(listen.finished) })
}

// SignInStartup answers a channel closed once the shell has finished starting
// the sign-in applications or has gone. It refuses where this process was not
// started by the shell, since then there is no start-up of its own to hear.
func (*Events) SignInStartup(ctx context.Context) (<-chan struct{}, error) {
	shell, err := shellProcessID()
	if err != nil {
		return nil, err
	}
	parent, err := parentProcessID(uint32(os.Getpid()))
	if err != nil {
		return nil, err
	}
	if parent != shell {
		return nil, fmt.Errorf("this agent was not started by the shell (process %d) but by process %d",
			shell, parent)
	}
	return listenToStartup(ctx, shell)
}

// listenToStartup listens for the given shell process finishing its sign-in
// start-up or ending, until ctx ends.
func listenToStartup(ctx context.Context, shell uint32) (<-chan struct{}, error) {
	process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, shell)
	if err != nil {
		return nil, fmt.Errorf("opening the shell's process: %w", err)
	}
	listen := &startupListen{finished: make(chan struct{})}
	id := keepListen(listen)
	subscription, err := subscribeToStartup(shell, id)
	if err != nil {
		dropListen(id)
		_ = windows.CloseHandle(process)
		return nil, err
	}
	var wait uintptr
	registered, _, err := pRegisterWaitForOne.Call(uintptr(unsafe.Pointer(&wait)), uintptr(process),
		shellGoneCallback, id, noTimeout, executeOnlyOnce)
	if registered == 0 {
		_, _, _ = pEvtClose.Call(subscription)
		dropListen(id)
		_ = windows.CloseHandle(process)
		return nil, fmt.Errorf("waiting on the shell's process: %w", err)
	}
	go func() {
		<-ctx.Done()
		_, _, _ = pUnregisterWaitEx.Call(wait, callbacksFinished)
		_, _, _ = pEvtClose.Call(subscription)
		_ = windows.CloseHandle(process)
		dropListen(id)
	}()
	return listen.finished, nil
}

// subscribeToStartup asks the event log for the shell's RunOnce finish, from
// the oldest record on.
func subscribeToStartup(shell uint32, id uintptr) (uintptr, error) {
	channel, err := windows.UTF16PtrFromString(shellCoreChannel)
	if err != nil {
		return 0, err
	}
	query, err := windows.UTF16PtrFromString(fmt.Sprintf(
		"*[System[EventID=%d and Execution[@ProcessID=%d]] and EventData[Data[@Name='KeyName']='%s']]",
		enumerationEnded, shell, runOnceKey))
	if err != nil {
		return 0, err
	}
	subscription, _, err := pEvtSubscribe.Call(0, 0, uintptr(unsafe.Pointer(channel)),
		uintptr(unsafe.Pointer(query)), 0, id, startupEventCallback, fromOldestRecord)
	if subscription == 0 {
		return 0, fmt.Errorf("listening to the shell's start-up: %w", err)
	}
	return subscription, nil
}

// onStartupEvent hears the subscription, whatever its action: a delivery is
// the finish itself, while an error means nothing more will be heard, which
// ends the listening too rather than leaving it open with nobody to close it.
func onStartupEvent(_, id, _ uintptr) uintptr {
	if listen := listenFor(id); listen != nil {
		listen.finish()
	}
	return 0
}

// onShellGone hears the shell's process end.
func onShellGone(id, _ uintptr) uintptr {
	if listen := listenFor(id); listen != nil {
		listen.finish()
	}
	return 0
}

// keepListen files a listener under a fresh id, the context Windows hands back
// to each callback.
func keepListen(listen *startupListen) uintptr {
	startupsLock.Lock()
	defer startupsLock.Unlock()
	lastStartup++
	startups[lastStartup] = listen
	return lastStartup
}

// listenFor answers the listener filed under an id, nil once it is dropped.
func listenFor(id uintptr) *startupListen {
	startupsLock.Lock()
	defer startupsLock.Unlock()
	return startups[id]
}

// dropListen forgets a listener.
func dropListen(id uintptr) {
	startupsLock.Lock()
	defer startupsLock.Unlock()
	delete(startups, id)
}

// shellProcessID answers the process that owns the desktop's shell window.
func shellProcessID() (uint32, error) {
	shell, _, _ := pGetShellWindow.Call()
	if shell == 0 {
		return 0, fmt.Errorf("no shell is running")
	}
	var pid uint32
	_, _, _ = pGetWindowThreadProcessID.Call(shell, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return 0, fmt.Errorf("the shell's process could not be read")
	}
	return pid, nil
}

// parentProcessID answers the process that started the one given.
func parentProcessID(pid uint32) (uint32, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, fmt.Errorf("listing the running programs: %w", err)
	}
	defer func() { _ = windows.CloseHandle(snapshot) }()
	entry := windows.ProcessEntry32{}
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if entry.ProcessID == pid {
			return entry.ParentProcessID, nil
		}
	}
	return 0, fmt.Errorf("this agent's own process was not listed")
}
