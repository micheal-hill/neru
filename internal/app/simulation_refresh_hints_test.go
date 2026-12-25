package app_test

import (
	"context"
	"image"
	"slices"
	"strings"
	"testing"

	"github.com/y3owk1n/neru/internal/adapter/ipc"
	"github.com/y3owk1n/neru/internal/config"
	"github.com/y3owk1n/neru/internal/derrors"
	"github.com/y3owk1n/neru/internal/domain"
	"github.com/y3owk1n/neru/internal/domain/element"
)

// refreshHintsKey binds refresh_hints inside hints mode.
const refreshHintsKey = "Ctrl+R"

// refreshHintsConfig binds hintsHotkey to activation and refreshHintsKey to
// refresh_hints.
func refreshHintsConfig(activation string) *config.Config {
	cfg := simConfig()
	cfg.Hotkeys.Bindings[hintsHotkey] = []string{activation}
	cfg.Hints.Hotkeys[refreshHintsKey] = config.StringOrStringArray{"action refresh_hints"}

	return cfg
}

// runRefreshHints sends refresh_hints the way `neru action refresh_hints` does.
func runRefreshHints(sim *simHarness) ipc.Response {
	return sim.app.HandleCommand(context.Background(), ipc.Command{
		Action: domain.CommandAction,
		Args:   []string{"refresh_hints"},
	})
}

func TestSimulation_RefreshHintsNewElements(t *testing.T) {
	save := simElement(t, "save", image.Rect(100, 100, 220, 140), "Save")
	sim := newSimHarness(t, refreshHintsConfig("hints --role button"),
		[]*element.Element{save})

	sim.pressHotkey(hintsHotkey)
	sim.waitMode(domain.ModeHints)
	sim.waitFor("one label drawn", func() bool { return len(sim.overlay.lastHintLabels()) == 1 })

	sim.ax.setElements([]*element.Element{
		save,
		simElement(t, "cancel", image.Rect(300, 100, 420, 140), "Cancel"),
	})

	sim.press(refreshHintsKey)
	sim.waitFor("the new element labeled", func() bool {
		return len(sim.overlay.lastHintLabels()) == 2
	})

	if mode := sim.app.CurrentMode(); mode != domain.ModeHints {
		t.Fatalf("refresh left hints for %v", mode)
	}

	filters := sim.ax.scanFilters()
	filtered, refreshed := filters[0].Roles, filters[len(filters)-1].Roles

	if !slices.Equal(refreshed, filtered) {
		t.Fatalf("refresh scanned roles %v, want the session's %v", refreshed, filtered)
	}

	// Without the flag the scan gets the configured roles, which lets the check
	// above tell a kept filter from a dropped one.
	sim.press("Escape")
	sim.waitMode(domain.ModeIdle)

	resp := sim.app.HandleCommand(context.Background(), ipc.Command{Action: domain.ModeNameHints})
	if !resp.Success {
		t.Fatalf("plain hints activation failed: %s (%s)", resp.Message, resp.Code)
	}

	sim.waitMode(domain.ModeHints)

	filters = sim.ax.scanFilters()
	if unfiltered := filters[len(filters)-1].Roles; slices.Equal(unfiltered, filtered) {
		t.Fatalf(
			"the default scan used the filtered roles %v, so the test cannot tell them apart",
			filtered,
		)
	}
}

func TestSimulation_RefreshHintsStrategy(t *testing.T) {
	sim := newSimHarness(t, refreshHintsConfig("hints --strategy contour,axtree"), nil)
	sim.desktop.focusWindow(image.Rect(100, 100, 900, 700))

	sim.pressHotkey(hintsHotkey)
	sim.waitMode(domain.ModeHints)
	sim.waitFor("contour captured on entry", func() bool {
		return len(sim.vision.onScreenAtCaptures()) == 1
	})

	sim.press(refreshHintsKey)
	sim.waitFor("contour captured again on refresh", func() bool {
		return len(sim.vision.onScreenAtCaptures()) == 2
	})

	if mode := sim.app.CurrentMode(); mode != domain.ModeHints {
		t.Fatalf("refresh left hints for %v", mode)
	}
}

func TestSimulation_StrategyFallback(t *testing.T) {
	save := simElement(t, "save", image.Rect(100, 100, 220, 140), "Save")
	errCapture := derrors.New(derrors.CodeActionFailed, "capture failed")

	for _, testCase := range []struct {
		name     string
		command  string
		elements []*element.Element
		captures int
		wantIdle bool
	}{
		{"first entry works", "hints --strategy axtree,vision,contour", []*element.Element{save}, 0, false},
		{"empty tree, then failed vision", "hints --strategy axtree,vision,contour", nil, 1, false},
		{"last entry fails", "hints --strategy axtree,vision", nil, 0, true},
		{"one strategy has no fallback", "hints --strategy vision", nil, 0, true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			sim := newSimHarness(t, refreshHintsConfig("hints"), testCase.elements)
			sim.desktop.focusWindow(image.Rect(100, 100, 900, 700))
			sim.vision.DetectElementsFunc = func(
				context.Context, image.Rectangle, config.HintsVisionConfig, bool,
			) ([]*element.Element, error) {
				return nil, errCapture
			}

			resp := sim.app.HandleCommand(context.Background(), ipc.Command{
				Action: domain.ModeNameHints,
				Args:   strings.Fields(testCase.command)[1:],
			})
			if resp.Success == testCase.wantIdle {
				t.Fatalf("success = %v (%s)", resp.Success, resp.Message)
			}

			if idle := sim.app.CurrentMode() == domain.ModeIdle; idle != testCase.wantIdle {
				t.Fatalf("idle = %v, want %v", idle, testCase.wantIdle)
			}

			if got := len(sim.vision.onScreenAtCaptures()); got != testCase.captures {
				t.Fatalf("contour ran %d times, want %d", got, testCase.captures)
			}
		})
	}
}

// Pressing the command again after a fallback steps on from the strategy that
// worked, and a refresh stays on it.
func TestSimulation_StrategyFallbackCycle(t *testing.T) {
	cfg := refreshHintsConfig("hints")
	sim := newSimHarness(t, cfg, nil)
	sim.desktop.focusWindow(image.Rect(100, 100, 900, 700))

	run := func() {
		t.Helper()

		resp := sim.app.HandleCommand(context.Background(), ipc.Command{
			Action: domain.ModeNameHints,
			Args:   []string{"--strategy", "axtree,contour"},
		})
		if !resp.Success {
			t.Fatalf("hints failed: %s", resp.Message)
		}
	}

	run()

	scans := len(sim.ax.scanFilters())

	if resp := runRefreshHints(sim); !resp.Success {
		t.Fatalf("refresh failed: %s", resp.Message)
	}

	if got := len(sim.vision.onScreenAtCaptures()); got != 2 {
		t.Fatalf("contour ran %d times after the refresh, want 2", got)
	}

	// The next entry is axtree, still empty, so it wraps back to contour.
	run()

	if got := len(sim.vision.onScreenAtCaptures()); got != 3 {
		t.Fatalf("contour ran %d times after cycling, want 3", got)
	}

	if len(sim.ax.scanFilters()) <= scans {
		t.Fatal("cycling did not try axtree")
	}
}

func TestSimulation_RefreshHintsErrors(t *testing.T) {
	save := simElement(t, "save", image.Rect(100, 100, 220, 140), "Save")
	sim := newSimHarness(t, refreshHintsConfig("hints"), []*element.Element{save})

	if resp := runRefreshHints(sim); resp.Success {
		t.Fatalf("refresh_hints outside hints mode succeeded: %s", resp.Message)
	}

	sim.pressHotkey(hintsHotkey)
	sim.waitMode(domain.ModeHints)
	sim.waitFor("hints drawn", func() bool { return sim.overlay.hintDrawCount() > 0 })

	sim.ax.setElements(nil)

	if resp := runRefreshHints(sim); resp.Success {
		t.Fatalf("refresh_hints that found nothing succeeded: %s", resp.Message)
	}

	sim.waitMode(domain.ModeIdle)
}

// TestSimulation_HintsNothingToLabel is the regression test
// for #1982.
func TestSimulation_HintsNothingToLabel(t *testing.T) {
	second := image.Rect(1920, 0, 3840, 1080)

	tests := []struct {
		name     string
		elements []*element.Element
	}{
		{name: "nothing clickable"},
		{
			name: "every element on the other display",
			elements: []*element.Element{
				simElement(t, "save", image.Rect(2000, 100, 2120, 140), "Save"),
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			sim := newSimHarnessWithDisplays(t, simConfig(), test.elements, []simDisplay{
				{name: mainDisplayName, bounds: simScreen},
				{name: secondDisplayName, bounds: second},
			})

			resp := sim.app.HandleCommand(
				context.Background(),
				ipc.Command{Action: domain.ModeNameHints},
			)
			if resp.Success || resp.Code != ipc.CodeActionFailed ||
				resp.Message != "no hints found on this screen" {
				t.Fatalf("hints = %+v, want ERR_ACTION_FAILED saying no hints were found", resp)
			}

			if mode := sim.app.CurrentMode(); mode != domain.ModeIdle {
				t.Fatalf("a refused activation left the mode at %v", mode)
			}
		})
	}
}
