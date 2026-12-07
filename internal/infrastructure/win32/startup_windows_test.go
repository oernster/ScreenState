//go:build windows

package win32

import (
	"context"
	"os/exec"
	"testing"
	"time"
)

// hearingPatience bounds how long a test waits to hear Windows. It is the
// harness's limit, not the product's: reaching it fails the test rather than
// hanging the suite.
const hearingPatience = 10 * time.Second

// heard waits for a listener to close, failing the test where it does not.
func heard(t *testing.T, finished <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-finished:
	case <-time.After(hearingPatience):
		t.Fatalf("%s was never heard", what)
	}
}

// The shell of this session finished its sign-in start-up before any test ran,
// so a subscription from the oldest record hears that finish (FR-089).
func TestTheShellsStartupFinishIsHeard(t *testing.T) {
	shell, err := shellProcessID()
	if err != nil {
		t.Skipf("no shell to listen to here: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	finished, err := listenToStartup(ctx, shell)
	if err != nil {
		t.Fatalf("listening to the shell's start-up: %v", err)
	}
	heard(t, finished, "the shell's RunOnce finish")
}

// A process that ends is heard ending: a shell that has gone writes nothing
// more, so its going ends the listening too.
func TestAProcessEndingIsHeard(t *testing.T) {
	command := exec.Command("cmd.exe", "/c", "exit 0")
	if err := command.Start(); err != nil {
		t.Fatalf("starting a process to watch end: %v", err)
	}
	// Go holds the process's handle until Wait, so its id stays valid to open.
	defer func() { _ = command.Wait() }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	finished, err := listenToStartup(ctx, uint32(command.Process.Pid))
	if err != nil {
		t.Fatalf("listening to a process: %v", err)
	}
	heard(t, finished, "the process ending")
}

// A test is started by go, not by the shell, so there is no start-up of its own
// to hear: the agent says so rather than listening for something that will
// never come.
func TestSignInStartupRefusesWhereTheShellDidNotStartThisProcess(t *testing.T) {
	if _, err := shellProcessID(); err != nil {
		t.Skipf("no shell here: %v", err)
	}
	if _, err := NewEvents().SignInStartup(context.Background()); err == nil {
		t.Fatal("a process the shell did not start was told it could hear the shell's start-up")
	}
}
