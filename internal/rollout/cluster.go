package rollout

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/state"
)

// ClusterChange is a change the cluster makes as a whole, such as a
// Kubernetes upgrade, which walks the nodes by itself. Its context is not
// cancelled by Ctrl-C, so that the change is never cut off halfway.
type ClusterChange func(ctx context.Context, port cluster.Port) error

// RunCluster takes the pod baseline, runs change once, bounded by
// Timeouts.ClusterChange, and then runs the gate on every node, control
// planes first, without the boot ID step. It returns the state each node is
// left in, also on error.
func RunCluster(ctx context.Context, port cluster.Port, nodes []state.Node, change ClusterChange, opts Options) (Report, error) {
	ordered := slices.Clone(nodes)
	slices.SortStableFunc(ordered, func(a, b state.Node) int { return cmp.Compare(roleOrder(a.Role), roleOrder(b.Role)) })
	r := newRunner(port, nil, opts, ordered)

	return r.report, r.runCluster(ctx, change)
}

func (r *runner) runCluster(ctx context.Context, change ClusterChange) error {
	baseline, err := r.takeBaseline(ctx)
	if err != nil {
		return err
	}
	r.baseline = baseline
	r.setAll(Changing)
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.opts.Timeouts.ClusterChange)
	defer cancel()
	if err := change(cctx, r.port); err != nil {
		return err
	}
	r.setAll(Changed)
	for i := range r.report {
		if err := ctx.Err(); err != nil {
			return err
		}
		s := r.session(i)
		n := s.current.Node
		fmt.Fprintf(r.opts.Out, "%s (%s, %s)\n", n.Hostname, n.Address, n.Role)
		if err := r.gate(ctx, s, n); err != nil {
			return fmt.Errorf("%s: %w", n.Hostname, err)
		}
		s.current.State = Done
		s.Logf("%s", Done)
	}

	return nil
}

func (r *runner) setAll(st State) {
	for i := range r.report {
		r.report[i].State = st
	}
}

func newRunner(port cluster.Port, action Action, opts Options, nodes []state.Node) *runner {
	r := &runner{port: port, action: action, opts: opts, report: make(Report, len(nodes))}
	if r.opts.Drainer == nil {
		r.opts.Drainer = SimpleDrain{}
	}
	if r.opts.Out == nil {
		r.opts.Out = io.Discard
	}
	if r.opts.Sleep == nil {
		r.opts.Sleep = sleep
	}
	for i, n := range nodes {
		r.report[i] = NodeStatus{Node: n}
	}

	return r
}

// session is the Session of the i-th node of the report.
func (r *runner) session(i int) *Session {
	return &Session{Port: r.port, Timeouts: r.opts.Timeouts, out: r.opts.Out, current: &r.report[i], sleep: r.opts.Sleep}
}
