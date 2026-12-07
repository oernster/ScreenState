package structural

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The rulings below are not style. Each one is a decision recorded in the
// specification that a later edit could undo without anybody noticing, so each is
// held by a test rather than by a reader remembering it.

// terminationVerbs are the things a restore may never do to a window or a process
// (FR-029). The interface is the place to stop it: a method that does not exist
// cannot be called, so no reviewer has to catch the call.
var terminationVerbs = []string{"terminate", "kill", "quit", "exit", "destroy"}

// mayClose names the only methods above the Windows layer allowed to speak of
// closing.
//
// Closing was forbidden outright until FR-064, when the user asked for it: most
// of the applications that start with Windows go to the notification area when
// their window closes, which is where they were wanted. It stayed a decision
// rather than becoming a habit, so the exemption is a list of three names: one
// that asks a window to close and two that carry the setting deciding whether
// it is asked at all. A fourth is closing spreading through the product, which
// is what this list exists to stop.
var mayClose = map[string]bool{
	"Close":             true,
	"CloseStrangers":    true,
	"SetCloseStrangers": true,
}

// portMethods is every method a port above the Windows layer offers, each read
// against FR-029 and FR-064 when it was added. A list of verbs to refuse passes
// whatever it did not think of (End, Shutdown and Dismiss walked past the old
// one), so a method not listed here fails until somebody has read it and put
// it here.
var portMethods = map[string]bool{
	"Ceiling": true, "Close": true, "CloseStrangers": true, "Default": true,
	"Delete": true, "Displays": true, "Enabled": true, "FlashSeries": true,
	"Flashing": true, "Latest": true, "Launch": true, "Load": true,
	"Names": true, "Next": true, "Now": true, "NudgeTaskbars": true,
	"Place": true, "Preparing": true, "Ready": true, "RebuildTaskbarButton": true,
	"Restack": true, "Running": true, "Save": true, "SetCeiling": true,
	"SetCloseStrangers": true, "SetEnabled": true, "SetSkippedVersion": true,
	"SetUpdateCheckEnabled": true, "SignInStartup": true, "SkippedVersion": true, "Sleep": true,
	"StackingOrder": true, "Step": true, "Touched": true, "Unreadable": true,
	"UpdateCheckEnabled": true, "Watch": true, "Window": true, "Windows": true,
}

// terminationCalls name the ways a Go program ends somebody else's program. None
// of them belongs above the Windows layer; none belongs in this product at all.
// The layers this test covers are simply the ones that could reach for one while
// looking innocent.
var terminationCalls = []string{
	"TerminateProcess", "taskkill", "WM_CLOSE", "WM_QUIT",
	".Kill()", ".Signal(", "EndTask",
}

// windowsOnly names what may not appear above the infrastructure layer. The
// product is for Windows; the decisions about what a profile means are not.
var windowsOnly = []string{"syscall", "unsafe", "golang.org/x/sys"}

// portableLayers are the layers held to both rules.
var portableLayers = map[string]bool{"domain": true, "application": true}

// TestNothingAboveInfrastructureCanEndAProgram is FR-029 expressed as a shape
// rather than as a rule: ending somebody else's program is not reachable from
// the two layers that decide what a profile means, because a method that does
// not exist cannot be called.
//
// Closing a window is now reachable, by three named methods and no others
// (FR-064). The measurement behind the old blanket ban still stands, that
// closing a window ends some applications outright and takes whatever was
// unsaved in them, which is why closing is something the user turns on and why
// the exemption is a list rather than a relaxation.
func TestNothingAboveInfrastructureCanEndAProgram(t *testing.T) {
	root := repoRoot(t)
	for _, path := range goFiles(t) {
		if !portableLayers[layerOf(root, path)] || strings.HasSuffix(path, "_test.go") {
			continue
		}
		for _, method := range interfaceMethods(t, path) {
			if !portMethods[method] {
				t.Errorf("%s: the port offers %s, which no one has read against FR-029: "+
					"read it, then list it in portMethods", filepath.Base(path), method)
			}
			lowered := strings.ToLower(method)
			for _, verb := range terminationVerbs {
				if strings.Contains(lowered, verb) {
					t.Errorf("%s: the port offers %s: a restore terminates nothing (FR-029)",
						filepath.Base(path), method)
				}
			}
			if strings.Contains(lowered, "close") && !mayClose[method] {
				t.Errorf("%s: the port offers %s: only the three methods FR-064 names may close a window",
					filepath.Base(path), method)
			}
		}
		raw := readSource(t, path)
		for _, call := range terminationCalls {
			if strings.Contains(raw, call) {
				t.Errorf("%s reaches for %s: a restore closes and terminates nothing (FR-029)",
					filepath.Base(path), call)
			}
		}
	}
}

// TestTheDecisionsStayPortable keeps Windows out of the two layers that decide
// what a profile means. It is what lets every rule in this product be tested on a
// machine with no desktop at all.
func TestTheDecisionsStayPortable(t *testing.T) {
	root := repoRoot(t)
	for _, path := range goFiles(t) {
		if !portableLayers[layerOf(root, path)] {
			continue
		}
		for _, imported := range importsOf(t, path) {
			for _, banned := range windowsOnly {
				if imported == banned || strings.HasPrefix(imported, banned) {
					t.Errorf("%s imports %s: %s decides what a profile means, not how Windows does it",
						filepath.Base(path), imported, layerOf(root, path))
				}
			}
		}
	}
}

// timingsHome is the one file allowed to state a duration. Everything else reads
// the policy it is given.
const timingsHome = "ports.go"

// timingLiterals are the ways a duration gets written into code.
var timingLiterals = []string{"time.Second", "time.Minute", "time.Hour", "time.Millisecond"}

// TestEveryTimingHasOneHome holds the ceiling's default, its bounds and the step
// it is set in in a single place. A second copy of one of them is how a value the
// user set stops being the value the product uses, with nothing raising a word
// about it.
func TestEveryTimingHasOneHome(t *testing.T) {
	root := repoRoot(t)
	for _, path := range goFiles(t) {
		if layerOf(root, path) != "application" || strings.HasSuffix(path, "_test.go") {
			continue
		}
		if filepath.Base(path) == timingsHome {
			continue
		}
		raw := readSource(t, path)
		for _, literal := range timingLiterals {
			if strings.Contains(raw, literal) {
				t.Errorf("%s states %s: the timings live in %s and reach the services as a Policy",
					filepath.Base(path), literal, timingsHome)
			}
		}
	}
}

// nameHome is the one file allowed to write the product's name down.
const nameHome = "product.go"

// TestTheProductIsNamedOnce keeps the name in one place. It reaches a path, a
// mutex, a log line and a menu entry; a second copy is how a rename leaves one
// surface still announcing a product that no longer exists, which has happened
// in this account before and was found only by reading the screen.
//
// It governs string literals, which are what a user reads and what a path is
// built from. A comment naming the product is prose and breaks nothing.
//
// The name is looked for anywhere inside a literal rather than as a literal of
// its own: "Quit ScreenState" is exactly the copy that survives a rename; a
// check for the quoted name alone walks straight past it. The first version of
// this test did walk past it; a planted violation is what said so.
func TestTheProductIsNamedOnce(t *testing.T) {
	root := repoRoot(t)
	name := productNameValue(t)
	for _, path := range goFiles(t) {
		if strings.HasSuffix(path, "_test.go") || filepath.Base(path) == nameHome {
			continue
		}
		for _, literal := range stringLiterals(t, path) {
			if !strings.Contains(literal, name) {
				continue
			}
			relative, _ := filepath.Rel(root, path)
			t.Errorf("%s writes the product's name down in %q: it is held in %s and read from there",
				filepath.ToSlash(relative), literal, nameHome)
		}
	}
}

// launchShowState is the only show state an application may be started with
// (FR-077): displayed without being activated.
const launchShowState = "swShowNoActivate"

// TestNothingIsStartedInFront holds FR-077. The agent holds no right to the
// foreground at sign-in, so an application started with any show state that
// activates is refused the front and has its taskbar button marked red. Every
// call to ShellExecute must therefore end with the one show state that does not
// ask for the front.
//
// A call is any call through a selector naming ShellExecute, on either side of
// the dot: pShellExecute.Call and windows.ShellExecute alike. Reaching one any
// other way through a selector (taking its address, holding the method as a
// value) fails too, since that is a call this test could not read. What it
// cannot see is a procedure renamed to something without ShellExecute in it.
func TestNothingIsStartedInFront(t *testing.T) {
	calls := 0
	for _, path := range goFiles(t) {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", path, err)
		}
		called := map[*ast.SelectorExpr]bool{}
		ast.Inspect(parsed, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || !namesShellExecute(selector) {
				return true
			}
			if !strings.Contains(strings.ToLower(selector.Sel.Name), shellExecute) && selector.Sel.Name != "Call" {
				return true
			}
			called[selector] = true
			calls++
			if len(call.Args) == 0 {
				t.Errorf("%s calls %s with no show state (FR-077)", filepath.Base(path), selector.Sel.Name)
				return true
			}
			shown, ok := call.Args[len(call.Args)-1].(*ast.Ident)
			if !ok || shown.Name != launchShowState {
				t.Errorf("%s starts an application with a show state other than %s: "+
					"it would be refused the front and marked red (FR-077)",
					filepath.Base(path), launchShowState)
			}
			return true
		})
		ast.Inspect(parsed, func(node ast.Node) bool {
			selector, ok := node.(*ast.SelectorExpr)
			if ok && namesShellExecute(selector) && !called[selector] {
				t.Errorf("%s reaches ShellExecute through %s other than by calling it, "+
					"which this test cannot hold to FR-077", filepath.Base(path), selector.Sel.Name)
			}
			return true
		})
	}
	if calls == 0 {
		t.Fatal("no ShellExecuteW call was found: this test is no longer looking at the launcher")
	}
}

// shellExecute is the procedure's name as this test looks for it, lowered.
const shellExecute = "shellexecute"

// namesShellExecute reports whether a selector names ShellExecute on either
// side of its dot.
func namesShellExecute(selector *ast.SelectorExpr) bool {
	if strings.Contains(strings.ToLower(selector.Sel.Name), shellExecute) {
		return true
	}
	receiver, ok := selector.X.(*ast.Ident)
	return ok && strings.Contains(strings.ToLower(receiver.Name), shellExecute)
}

// stringLiterals returns every string literal in a file except the import
// paths, which carry the module's name and are not a copy of anything.
func stringLiterals(t *testing.T, path string) []string {
	t.Helper()
	parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("parsing %s: %v", path, err)
	}
	imported := make(map[*ast.BasicLit]struct{}, len(parsed.Imports))
	for _, item := range parsed.Imports {
		imported[item.Path] = struct{}{}
	}
	var found []string
	ast.Inspect(parsed, func(node ast.Node) bool {
		literal, ok := node.(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return true
		}
		if _, isImport := imported[literal]; isImport {
			return true
		}
		found = append(found, strings.Trim(literal.Value, "`\""))
		return true
	})
	return found
}

// productNameValue reads the name out of its home, so this test cannot drift
// from the value it is guarding.
func productNameValue(t *testing.T) string {
	t.Helper()
	source := readSource(t, filepath.Join(repoRoot(t), "internal", "product", nameHome))
	_, after, found := strings.Cut(source, "const Name = \"")
	if !found {
		t.Fatalf("%s does not declare Name", nameHome)
	}
	value, _, found := strings.Cut(after, `"`)
	if !found || value == "" {
		t.Fatalf("%s declares an empty name", nameHome)
	}
	return value
}

// interfaceMethods returns the names of every method declared on an interface in
// a file, which is the surface a caller can reach for.
func interfaceMethods(t *testing.T, path string) []string {
	t.Helper()
	parsed, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("parsing %s: %v", path, err)
	}
	var methods []string
	ast.Inspect(parsed, func(node ast.Node) bool {
		declared, ok := node.(*ast.InterfaceType)
		if !ok {
			return true
		}
		for _, field := range declared.Methods.List {
			for _, name := range field.Names {
				methods = append(methods, name.Name)
			}
		}
		return true
	})
	return methods
}

// readSource returns a file's text.
func readSource(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	return string(raw)
}
