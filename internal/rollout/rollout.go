// Package rollout changes a cluster's nodes strictly one at a time, control
// planes first, and checks between nodes that the cluster has recovered.
//
// Per node the engine runs:
//
//  1. Decide: the Action asks the node, read-only, whether and how it would
//     change it. A node that is up to date is not changed, but verified: it
//     must not be cordoned and must pass the gate without the boot ID step.
//     So a rerun of an interrupted rollout skips the nodes that are done
//     and never moves past a node that was changed but did not come back.
//  2. Confirm: the operator confirms the node (unless --yes).
//  3. Drain, when the change reboots the node or Options.ForceDrain is set:
//     cordon, evict (backing off while a PDB refuses), and wait until the
//     evicted pods are gone. The gate uncordons the node, unless it was
//     already cordoned before the run.
//  4. Execute: the Action changes the node.
//  5. The gate, in the order of GateSteps. Pod readiness is judged against
//     a baseline taken before the first node.
//
// Every wait has a timeout, and every read of the cluster a per-call
// deadline. A timeout or any error stops the rollout and leaves the node as
// it is; the next node is never touched. Cancelling the
// context (Ctrl-C) lets a running change finish, stops before the next
// step, and the Report says which node is left in which state.
package rollout

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/deepworx/minos/internal/cluster"
	"github.com/deepworx/minos/internal/state"
)

// GateSteps are the gate's checks in order: the one description of the gate
// for docs and help.
const GateSteps = "boot ID change (after a reboot) → node Ready → uncordon → " +
	"the kubelet runs the static pods Talos renders, Ready (control planes) → " +
	"etcd all-healthy and the node's apiserver up (control planes) → " +
	"no pod unready that was Ready before the rollout (Job pods and pods terminating at the start ignored)"

// Target is one node and the config the rollout brings it to.
type Target struct {
	Node   state.Node
	Config []byte
}

// Decision is what an Action would do to a node.
type Decision struct {
	// UpToDate skips the node: the action would change nothing.
	UpToDate bool
	// Reboot means the change reboots the node, so the node is drained
	// first and the gate waits for a new boot ID.
	Reboot bool
	// Mode is the apply mode an apply action decided on.
	Mode cluster.ApplyMode
	// Summary describes the change for the operator.
	Summary string
}

// Action is the per-node change a rollout makes: Apply or Upgrade.
type Action interface {
	// Decide asks the node, read-only, what the action would do.
	Decide(ctx context.Context, port cluster.Port, t Target) (Decision, error)
	// Execute changes the node. Its context is not cancelled by Ctrl-C, so
	// that a change is never cut off halfway.
	Execute(ctx context.Context, port cluster.Port, t Target, d Decision) error
}

// timedAction is an Action whose Execute needs another timeout than
// Timeouts.Step.
type timedAction interface {
	ExecuteTimeout(t Timeouts) time.Duration
}

// Drainer empties a node before a disruptive change. The node is cordoned
// when Drain returns, even on error.
type Drainer interface {
	Drain(ctx context.Context, s *Session, node state.Node) error
}

// ConfirmFunc asks the operator whether to go ahead with the node.
type ConfirmFunc func(ctx context.Context, node state.Node, d Decision) (bool, error)

// Timeouts bound every wait. Poll is the interval between two checks.
type Timeouts struct {
	Poll time.Duration
	// Step bounds one change call (apply, cordon, uncordon, eviction) and
	// one read (within a wait, at most the time the wait has left).
	Step time.Duration
	// Install bounds an upgrade's image pull, install and reboot call.
	Install time.Duration
	// ClusterChange bounds a change of the whole cluster, such as a
	// Kubernetes upgrade.
	ClusterChange time.Duration
	// Drain bounds the wait for the evicted pods to be gone.
	Drain time.Duration
	// Reboot bounds the wait for the boot ID to change.
	Reboot time.Duration
	// NodeReady bounds the wait for the Kubernetes node to be Ready.
	NodeReady time.Duration
	// ControlPlane bounds the wait for etcd and the node's apiserver.
	ControlPlane time.Duration
	// Pods bounds the wait until no pod is newly unready.
	Pods time.Duration
	// Eviction is the backoff for an eviction that a PDB refuses, and for
	// a drain call or read that fails with a transient error.
	Eviction Backoff
}

// Backoff retries a PDB-refused eviction, or a call that failed with a
// transient error, after Initial, doubling the wait up to Max, and gives up
// once the waits add up to GiveUp. A zero Backoff gives up at the first
// failure.
type Backoff struct {
	Initial time.Duration
	Max     time.Duration
	GiveUp  time.Duration
}

// DefaultTimeouts are the production timeouts.
func DefaultTimeouts() Timeouts {
	return Timeouts{
		Poll:          5 * time.Second,
		Step:          2 * time.Minute,
		Install:       15 * time.Minute,
		ClusterChange: time.Hour,
		Drain:         10 * time.Minute,
		Reboot:        15 * time.Minute,
		NodeReady:     10 * time.Minute,
		ControlPlane:  10 * time.Minute,
		Pods:          15 * time.Minute,
		Eviction:      Backoff{Initial: 5 * time.Second, Max: 2 * time.Minute, GiveUp: 10 * time.Minute},
	}
}

// Options tune a rollout.
type Options struct {
	// ControlPlanes are all control planes of the cluster, also those the
	// rollout does not touch. The etcd check asks them all.
	ControlPlanes []state.Node
	Timeouts      Timeouts
	// Confirm is asked before each node that would change. Nil confirms
	// every node.
	Confirm ConfirmFunc
	// Drainer drains before a reboot. Nil uses SimpleDrain.
	Drainer Drainer
	// ForceDrain drains every node that changes, also when the change does
	// not reboot it.
	ForceDrain bool
	// Sleep waits between eviction retries. Nil waits on a timer; tests
	// make it instant.
	Sleep func(ctx context.Context, d time.Duration) error
	// Out receives the line-oriented live view.
	Out io.Writer
}

// TimeoutError is a wait that ran out of time.
type TimeoutError struct {
	Node    string
	Waiting string
	After   time.Duration
	// Last is the last thing the wait saw.
	Last string
}

func (e *TimeoutError) Error() string {
	msg := fmt.Sprintf("%s: timed out after %s waiting for %s", e.Node, e.After, e.Waiting)
	if e.Last != "" {
		msg += " (last: " + e.Last + ")"
	}

	return msg
}

// ErrDeclined is returned when the operator declines a node.
var ErrDeclined = errors.New("declined by the operator")

// ErrCordoned is returned for an up-to-date node that is cordoned although
// this run did not cordon it, typically left so by an interrupted run.
var ErrCordoned = errors.New("up to date but cordoned, not by this run; check the node and uncordon it, then rerun")

// Session is a running rollout as a Drainer sees it.
type Session struct {
	Port     cluster.Port
	Timeouts Timeouts
	out      io.Writer
	current  *NodeStatus
	// uncordon is set once this run cordons the node, so that a node the
	// operator cordoned before the run stays cordoned.
	uncordon bool
	sleep    func(ctx context.Context, d time.Duration) error
}

// Sleep waits for d, or until ctx is cancelled.
func (s *Session) Sleep(ctx context.Context, d time.Duration) error {
	return s.sleep(ctx, d)
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Logf writes a progress line for the current node.
func (s *Session) Logf(format string, args ...any) {
	fmt.Fprintf(s.out, "  %s: %s\n", s.current.Node.Hostname, fmt.Sprintf(format, args...))
}

// Change runs a call that changes the cluster. Ctrl-C does not cut it off;
// only the step timeout does.
// A transient error is retried per Timeouts.Eviction.
func (s *Session) Change(ctx context.Context, fn func(ctx context.Context) error) error {
	return s.retryTransient(ctx, func() error { return s.change(ctx, s.Timeouts.Step, fn) })
}

func (s *Session) change(ctx context.Context, timeout time.Duration, fn func(ctx context.Context) error) error {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()

	return fn(cctx)
}

// Read runs a call that only reads the cluster, bounded by the step
// timeout. Ctrl-C cuts it off. A transient error is retried per
// Timeouts.Eviction.
func (s *Session) Read(ctx context.Context, fn func(ctx context.Context) error) error {
	return s.retryTransient(ctx, func() error { return read(ctx, s.Timeouts.Step, fn) })
}

// retryTransient runs attempt again, with the backoff of Timeouts.Eviction,
// while it fails with a transient error, such as a connection the API
// endpoint reset. Each attempt gets its own step timeout.
func (s *Session) retryTransient(ctx context.Context, attempt func() error) error {
	b := s.Timeouts.Eviction
	delay := b.Initial
	var waited time.Duration
	for {
		err := attempt()
		if !cluster.IsTransient(err) || delay <= 0 || waited >= b.GiveUp {
			return err
		}
		s.Logf("  %v, retry in %s", err, delay)
		if err := s.Sleep(ctx, delay); err != nil {
			return err
		}
		waited += delay
		delay = min(2*delay, b.Max)
	}
}

func read(ctx context.Context, timeout time.Duration, fn func(ctx context.Context) error) error {
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return fn(rctx)
}

// Cordon cordons the current node and records it in the report. A node that
// is already cordoned stays so after the gate.
func (s *Session) Cordon(ctx context.Context) error {
	cordoned, err := s.cordoned(ctx)
	if err != nil {
		return err
	}
	s.current.Cordoned = true
	if cordoned {
		s.Logf("already cordoned before this run, stays cordoned")

		return nil
	}
	s.Logf("cordon")
	s.uncordon = true

	return s.Change(ctx, func(ctx context.Context) error { return s.Port.Cordon(ctx, s.current.Node.Hostname) })
}

// cordoned reads whether the current node is cordoned.
func (s *Session) cordoned(ctx context.Context) (bool, error) {
	var cordoned bool
	err := s.Read(ctx, func(ctx context.Context) error {
		var err error
		cordoned, err = s.Port.NodeCordoned(ctx, s.current.Node.Hostname)

		return err
	})
	if err != nil {
		return false, fmt.Errorf("cordon state: %w", err)
	}

	return cordoned, nil
}

// Uncordon uncordons the current node and records it in the report.
func (s *Session) Uncordon(ctx context.Context) error {
	s.Logf("uncordon")
	if err := s.Change(ctx, func(ctx context.Context) error { return s.Port.Uncordon(ctx, s.current.Node.Hostname) }); err != nil {
		return err
	}
	s.current.Cordoned = false
	s.uncordon = false

	return nil
}

// Wait polls check until it reports done, the timeout runs out, or ctx is
// cancelled. check returns a status that is printed whenever it changes.
// Errors from check count as "not yet": a rebooting node does not answer.
// Each check is bounded by the step timeout and by the time left, so a
// check that never answers is a failed poll and the wait still times out.
func (s *Session) Wait(ctx context.Context, what string, timeout time.Duration, check func(ctx context.Context) (bool, string, error)) error {
	s.Logf("waiting for %s", what)
	deadline := time.Now().Add(timeout)
	var last string
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var done bool
		var status string
		err := read(ctx, min(time.Until(deadline), s.Timeouts.Step), func(rctx context.Context) error {
			var err error
			done, status, err = check(rctx)

			return err
		})
		if err != nil {
			status = err.Error()
		}
		if done && err == nil {
			return nil
		}
		if status != last && status != "" {
			s.Logf("  %s", status)
		}
		last = status
		if time.Now().After(deadline) {
			return &TimeoutError{Node: s.current.Node.Hostname, Waiting: what, After: timeout, Last: last}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.Timeouts.Poll):
		}
	}
}

// Run rolls action out to the targets, control planes first, in declaration
// order within a role. It returns the state each target is left in, also on
// error.
func Run(ctx context.Context, port cluster.Port, action Action, targets []Target, opts Options) (Report, error) {
	ordered := slices.Clone(targets)
	slices.SortStableFunc(ordered, func(a, b Target) int {
		return cmp.Compare(roleOrder(a.Node.Role), roleOrder(b.Node.Role))
	})
	nodes := make([]state.Node, len(ordered))
	for i, t := range ordered {
		nodes[i] = t.Node
	}
	r := newRunner(port, action, opts, nodes)

	return r.report, r.run(ctx, ordered)
}

func roleOrder(r state.Role) int {
	if r == state.RoleControlPlane {
		return 0
	}

	return 1
}

type runner struct {
	port     cluster.Port
	action   Action
	opts     Options
	report   Report
	baseline map[string]bool
}

func (r *runner) run(ctx context.Context, targets []Target) error {
	baseline, err := r.takeBaseline(ctx)
	if err != nil {
		return err
	}
	r.baseline = baseline
	for i, t := range targets {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := r.node(ctx, r.session(i), t); err != nil {
			return fmt.Errorf("%s: %w", t.Node.Hostname, err)
		}
	}

	return nil
}

// takeBaseline records the pods that are not Ready, or are terminating,
// before the rollout starts. The gate ignores them. Pods are keyed by
// namespace/name, not UID: a terminating pod that comes back under the same
// name (a StatefulSet or CNPG instance pinned to a node a stopped run left
// cordoned) can only start once that node is uncordoned, so it must not hold
// up the gate of an earlier node.
func (r *runner) takeBaseline(ctx context.Context) (map[string]bool, error) {
	var pods []cluster.Pod
	err := r.read(ctx, func(ctx context.Context) error {
		var err error
		pods, err = r.port.Pods(ctx, "")

		return err
	})
	if err != nil {
		return nil, fmt.Errorf("pod baseline: %w", err)
	}
	ignored := map[string]bool{}
	for _, p := range pods {
		if !p.Ready || p.Terminating {
			ignored[p.Key()] = true
		}
	}
	fmt.Fprintf(r.opts.Out, "pod baseline: %d pods, %d not ready or terminating (ignored by the gate)\n", len(pods), len(ignored))

	return ignored, nil
}

// read bounds a read outside a wait by the step timeout.
func (r *runner) read(ctx context.Context, fn func(ctx context.Context) error) error {
	return read(ctx, r.opts.Timeouts.Step, fn)
}

func (r *runner) node(ctx context.Context, s *Session, t Target) error {
	st := s.current
	n := t.Node
	fmt.Fprintf(r.opts.Out, "%s (%s, %s)\n", n.Hostname, n.Address, n.Role)
	var d Decision
	err := r.read(ctx, func(ctx context.Context) error {
		var err error
		d, err = r.action.Decide(ctx, r.port, t)

		return err
	})
	if err != nil {
		return err
	}
	if d.UpToDate {
		st.State = UpToDate
		s.Logf("up to date, verifying it is healthy")

		return r.verify(ctx, s, n)
	}
	s.Logf("%s", d.Summary)
	if r.opts.Confirm != nil {
		ok, err := r.opts.Confirm(ctx, n, d)
		if err != nil {
			return err
		}
		if !ok {
			return ErrDeclined
		}
	}

	var bootID string
	if d.Reboot {
		err := s.Read(ctx, func(ctx context.Context) error {
			var err error
			bootID, err = r.port.BootID(ctx, n)

			return err
		})
		if err != nil {
			return fmt.Errorf("boot ID before the change: %w", err)
		}
	}
	if d.Reboot || r.opts.ForceDrain {
		st.State = Draining
		if err := r.opts.Drainer.Drain(ctx, s, n); err != nil {
			return fmt.Errorf("drain: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	st.State = Changing
	timeout := r.opts.Timeouts.Step
	if ta, ok := r.action.(timedAction); ok {
		timeout = ta.ExecuteTimeout(r.opts.Timeouts)
	}
	if err := s.change(ctx, timeout, func(cctx context.Context) error { return r.action.Execute(cctx, r.port, t, d) }); err != nil {
		return err
	}
	if d.Reboot {
		st.State = Rebooting
		if err := r.waitRebooted(ctx, s, n, bootID); err != nil {
			return err
		}
	}
	st.State = Changed

	if err := r.gate(ctx, s, n); err != nil {
		return err
	}
	st.State = Done
	if d.Mode == cluster.ModeStaged {
		st.State = Staged
	}
	s.Logf("%s", st.State)

	return nil
}

// waitRebooted waits until the node's boot ID is no longer bootID.
func (r *runner) waitRebooted(ctx context.Context, s *Session, n state.Node, bootID string) error {
	return s.Wait(ctx, "the reboot (boot ID change)", r.opts.Timeouts.Reboot, func(ctx context.Context) (bool, string, error) {
		id, err := r.port.BootID(ctx, n)

		return err == nil && id != bootID, "", err
	})
}

// gate waits until the node and the cluster have recovered from the change.
// After a reboot it runs once the boot ID has changed.
func (r *runner) gate(ctx context.Context, s *Session, n state.Node) error {
	tm := r.opts.Timeouts
	err := s.Wait(ctx, "node Ready", tm.NodeReady, func(ctx context.Context) (bool, string, error) {
		ready, err := r.port.NodeReady(ctx, n.Hostname)

		return ready, "node not Ready", err
	})
	if err != nil {
		return err
	}
	if s.uncordon {
		if err := s.Uncordon(ctx); err != nil {
			return fmt.Errorf("uncordon: %w", err)
		}
	}
	if n.Role == state.RoleControlPlane {
		if err := r.waitStaticPods(ctx, s, n); err != nil {
			return err
		}
		err := s.Wait(ctx, "etcd all healthy and the apiserver up", tm.ControlPlane, func(ctx context.Context) (bool, string, error) {
			return r.controlPlaneHealthy(ctx, n)
		})
		if err != nil {
			return err
		}
	}

	return s.Wait(ctx, "no newly unready pods", tm.Pods, r.podsRecovered)
}

// verify checks an up-to-date node before the rollout moves past it: not
// cordoned, then the gate without the reboot step.
func (r *runner) verify(ctx context.Context, s *Session, n state.Node) error {
	cordoned, err := s.cordoned(ctx)
	if err != nil {
		return err
	}
	if cordoned {
		return ErrCordoned
	}
	if err := r.gate(ctx, s, n); err != nil {
		return err
	}
	s.Logf("up to date and healthy, skipped")

	return nil
}

func (r *runner) controlPlaneHealthy(ctx context.Context, n state.Node) (bool, string, error) {
	h, err := r.port.EtcdHealth(ctx, r.opts.ControlPlanes)
	if err != nil {
		return false, "", err
	}
	if problem := etcdProblem(h, r.opts.ControlPlanes); problem != "" {
		return false, "etcd: " + problem, nil
	}
	up, err := r.port.APIServerReady(ctx, n)
	if err != nil {
		return false, "", err
	}

	return up, "apiserver not ready", nil
}

// waitStaticPods waits until the node's kubelet runs, Ready, the static
// pods Talos renders, and the same ones on two polls in a row: Talos renders
// new definitions only after the apply returned.
func (r *runner) waitStaticPods(ctx context.Context, s *Session, n state.Node) error {
	var confirmed string

	return s.Wait(ctx, "the static pods Talos renders", r.opts.Timeouts.ControlPlane, func(ctx context.Context) (bool, string, error) {
		current, status, err := r.staticPodsCurrent(ctx, n)
		if err != nil || current == "" {
			confirmed = ""

			return false, status, err
		}
		done := current == confirmed
		confirmed = current

		return done, "static pods current, confirming on the next poll", nil
	})
}

// staticPodsCurrent returns the definitions of the node's static pods when
// its kubelet runs, Ready, the ones Talos renders, or else "" and what it
// waits for. Right after a no-reboot apply the kubelet still runs the old
// pods, Ready, until its next poll of Talos.
func (r *runner) staticPodsCurrent(ctx context.Context, n state.Node) (string, string, error) {
	pods, err := r.port.StaticPods(ctx, n)
	if err != nil {
		return "", "", err
	}
	var waiting, current []string
	for _, p := range pods {
		switch {
		case p.Rendered == "":
			waiting = append(waiting, p.Name+": Talos renders none")
		case p.Running == "":
			waiting = append(waiting, p.Name+": not running, Talos renders "+p.Rendered)
		case !p.Current():
			waiting = append(waiting, fmt.Sprintf("%s runs %s, Talos renders %s", p.Name, p.Running, p.Rendered))
		case !p.Ready:
			waiting = append(waiting, p.Name+" not Ready")
		}
		current = append(current, p.Name+" "+p.Rendered)
	}
	if len(pods) == 0 {
		waiting = append(waiting, "none listed")
	}
	if len(waiting) > 0 {
		return "", "static pods: " + strings.Join(waiting, ", "), nil
	}

	return strings.Join(current, ", "), "", nil
}

// etcdProblem describes why etcd is not all-healthy, or returns "".
// All-healthy means every control plane is a voting member without errors
// and all members agree on one leader.
func etcdProblem(h cluster.EtcdHealth, controlPlanes []state.Node) string {
	byHost := map[string]cluster.EtcdMember{}
	for _, m := range h.Members {
		byHost[m.Hostname] = m
	}
	var problems []string
	for _, cp := range controlPlanes {
		if _, ok := byHost[cp.Hostname]; !ok {
			problems = append(problems, cp.Hostname+" is not a member")
		}
	}
	var leader uint64
	for _, m := range h.Members {
		switch {
		case m.Err != nil:
			problems = append(problems, fmt.Sprintf("%s: %v", m.Hostname, m.Err))
		case m.Learner:
			problems = append(problems, m.Hostname+" is a learner")
		case len(m.Errors) > 0:
			problems = append(problems, fmt.Sprintf("%s: %s", m.Hostname, strings.Join(m.Errors, "; ")))
		case m.LeaderID == 0:
			problems = append(problems, m.Hostname+" sees no leader")
		case leader != 0 && m.LeaderID != leader:
			problems = append(problems, "members disagree on the leader")
		default:
			leader = m.LeaderID
		}
	}

	return strings.Join(problems, ", ")
}

// podsRecovered reports done when every pod is Ready, except pods that were
// unready or terminating in the baseline, Job-owned pods, and pods that ran to completion.
func (r *runner) podsRecovered(ctx context.Context) (bool, string, error) {
	pods, err := r.port.Pods(ctx, "")
	if err != nil {
		return false, "", err
	}
	var waiting []string
	for _, p := range pods {
		if p.Ready || r.baseline[p.Key()] || p.OwnedBy(cluster.OwnerJob) || p.Phase == cluster.PodSucceeded {
			continue
		}
		waiting = append(waiting, p.Key())
	}
	slices.Sort(waiting)
	if len(waiting) == 0 {
		return true, "", nil
	}

	return false, "pods not ready: " + strings.Join(waiting, ", "), nil
}
