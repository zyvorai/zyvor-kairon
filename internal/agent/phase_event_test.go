package agent

import "testing"

func TestPhaseEventMessage(t *testing.T) {
	for _, c := range []struct{ from, to, want string }{
		{"", "Running", "phase new -> Running"},
		{"", "Error", "phase new -> Error"},
		{"Running", "Halted", "phase Running -> Halted"},
	} {
		if got := phaseEventMessage(c.from, c.to); got != c.want {
			t.Errorf("phaseEventMessage(%q, %q) = %q, want %q", c.from, c.to, got, c.want)
		}
	}
}
