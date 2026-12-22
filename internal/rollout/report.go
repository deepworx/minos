package rollout

import (
	"fmt"
	"io"

	"github.com/deepworx/minos/internal/state"
)

// State is how far the rollout got with a node.
type State int

// Node states, in rollout order.
const (
	Untouched State = iota
	UpToDate
	Draining
	Changing
	Rebooting
	Changed
	Done
	// Staged is a staged apply that passed the gate. The config takes
	// effect at the node's next reboot.
	Staged
)

func (s State) String() string {
	switch s {
	case Untouched:
		return "untouched"
	case UpToDate:
		return "up to date, not changed"
	case Draining:
		return "draining, config not changed"
	case Changing:
		return "change sent, outcome unknown"
	case Rebooting:
		return "changed, rebooting"
	case Changed:
		return "changed, gate not passed"
	case Done:
		return "done"
	case Staged:
		return "staged, takes effect at next reboot"
	default:
		return fmt.Sprintf("state(%d)", int(s))
	}
}

// NodeStatus is the state a node is left in.
type NodeStatus struct {
	Node     state.Node
	State    State
	Cordoned bool
}

func (n NodeStatus) String() string {
	if n.Cordoned {
		return n.State.String() + ", cordoned"
	}

	return n.State.String()
}

// Report is the state of every target, in rollout order.
type Report []NodeStatus

// Print writes one line per node.
func (r Report) Print(w io.Writer) {
	for _, n := range r {
		fmt.Fprintf(w, "  %-20s %s\n", n.Node.Hostname, n)
	}
}
