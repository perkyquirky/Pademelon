package actions

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"pademelon/internal/clocks"
	"pademelon/internal/truenas"
)

// The zvol jobs.
const (
	ActionZvolMove    Action = "zvol-move"
	ActionZvolDestroy Action = "zvol-destroy"
)

// The steps of a zvol move.
const (
	StepCheck   = "check"
	StepCopy    = "copy"
	StepRepoint = "repoint"
	StepTasks   = "tasks"
)

// ErrBadMove marks a move request that fails validation.
var ErrBadMove = errors.New("bad move request")

// ZvolMover is the set of middleware calls for zvol moves.
type ZvolMover interface {
	Dataset(ctx context.Context, id string) (truenas.DatasetInfo, error)
	RenameDataset(ctx context.Context, id, newName string) error
	ReplicateLocal(ctx context.Context, source, target string) error
	DeleteZvol(ctx context.Context, id string) error
	CreateSnapshot(ctx context.Context, dataset, name string) (string, error)
}

// MoveOpts moves the zvol of one VM disk device to Target/Name.
type MoveOpts struct {
	Domain string `json:"domain"`
	VMID   int    `json:"vmId"`
	Device int    `json:"device"`
	Target string `json:"target"` // the parent dataset, for example nvme/vms
	Name   string `json:"name"`   // the zvol name under Target
}

const zvolPrefix = "/dev/zvol/"

func pool(dataset string) string {
	p, _, _ := strings.Cut(dataset, "/")
	return p
}

// SubmitZvolMove moves the zvol of a VM disk to another dataset. The VM
// must be stopped. In the same pool, the job renames the zvol. To another
// pool, the job copies the zvol with its snapshots, and keeps the old zvol
// until the user destroys it. The snapshot tasks of the old zvol follow.
func (s *Store) SubmitZvolMove(ctx context.Context, opts MoveOpts) (*Job, error) {
	if s.cfg.Mover == nil || s.cfg.Provisioner == nil {
		return nil, ErrMiddlewareOff
	}
	vm := s.lookupVM(s.cfg.Snapshot(), opts.Domain)
	if vm == nil || opts.VMID <= 0 {
		return nil, ErrUnknownDomain
	}
	if vm.State != "stopped" {
		return nil, fmt.Errorf("%w: %s is %s; stop it before you move a disk", ErrInvalidState, opts.Domain, vm.State)
	}
	if err := truenas.ValidDatasetName(opts.Target); err != nil {
		return nil, fmt.Errorf("%w: target: %v", ErrBadMove, err)
	}
	if opts.Name == "" || strings.ContainsAny(opts.Name, "/@ ") || strings.HasPrefix(opts.Name, ".") {
		return nil, fmt.Errorf("%w: zvol name %q is not a plain name", ErrBadMove, opts.Name)
	}
	devices, err := s.cfg.Provisioner.VMDevices(ctx, opts.VMID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrGuardUnavailable, err)
	}
	old := ""
	for _, d := range devices {
		if d.ID != opts.Device {
			continue
		}
		path, _ := d.Attributes["path"].(string)
		if d.Dtype != "DISK" || !strings.HasPrefix(path, zvolPrefix) {
			return nil, fmt.Errorf("%w: device %d is not a zvol disk", ErrBadMove, opts.Device)
		}
		old = strings.TrimPrefix(path, zvolPrefix)
	}
	if old == "" {
		return nil, fmt.Errorf("%w: %d under vm id %d", ErrUnknownDevice, opts.Device, opts.VMID)
	}
	dst := opts.Target + "/" + opts.Name
	if dst == old || strings.HasPrefix(dst, old+"/") {
		return nil, fmt.Errorf("%w: %s is the zvol itself or inside it", ErrBadMove, dst)
	}

	job := &Job{
		ID:        s.cfg.NewID(),
		Domain:    opts.Domain,
		Action:    ActionZvolMove,
		State:     StatePending,
		Requested: s.cfg.Now(),
		Steps: []JobStep{
			{Name: StepCheck, State: StepPending},
			{Name: StepCopy, State: StepPending},
			{Name: StepRepoint, State: StepPending},
			{Name: StepTasks, State: StepPending},
		},
		bound: clocks.ZvolMoveTimeout,
	}
	return s.registerProvision(job, func(ctx context.Context) (string, error) {
		return s.moveZvol(ctx, job, opts.Device, old, opts.Target, dst)
	})
}

func (s *Store) moveZvol(ctx context.Context, job *Job, device int, old, parent, dst string) (string, error) {
	m := s.cfg.Mover
	samePool := pool(old) == pool(dst)

	// --- check ---
	s.setStep(job, StepCheck, StepActive, "")
	src, err := m.Dataset(ctx, old)
	if err != nil {
		s.setStep(job, StepCheck, StepFailed, err.Error())
		return "", err
	}
	if src.Type != "VOLUME" {
		err := fmt.Errorf("%s is a %s, not a zvol", old, src.Type)
		s.setStep(job, StepCheck, StepFailed, err.Error())
		return "", err
	}
	target, err := m.Dataset(ctx, parent)
	if err != nil {
		s.setStep(job, StepCheck, StepFailed, "target: "+err.Error())
		return "", fmt.Errorf("target %s: %w", parent, err)
	}
	if _, err := m.Dataset(ctx, dst); err == nil {
		err := fmt.Errorf("%s exists already", dst)
		s.setStep(job, StepCheck, StepFailed, err.Error())
		return "", err
	} else if !errors.Is(err, truenas.ErrNoDataset) {
		s.setStep(job, StepCheck, StepFailed, err.Error())
		return "", err
	}
	if !samePool && target.Available < src.Used {
		err := fmt.Errorf("%s has %d bytes free; the zvol and its snapshots use %d", parent, target.Available, src.Used)
		s.setStep(job, StepCheck, StepFailed, err.Error())
		return "", err
	}
	s.setStep(job, StepCheck, StepDone, "")

	// --- copy ---
	s.setStep(job, StepCopy, StepActive, "")
	if samePool {
		if err := m.RenameDataset(ctx, old, dst); err != nil {
			s.setStep(job, StepCopy, StepFailed, err.Error())
			return "", err
		}
		s.setStep(job, StepCopy, StepDone, "renamed "+old+" to "+dst)
	} else {
		// A replication needs at least one snapshot to send.
		snap := "pademelon-move-" + s.cfg.Now().Format("2006-01-02_15-04-05")
		if _, err := m.CreateSnapshot(ctx, old, snap); err != nil {
			s.setStep(job, StepCopy, StepFailed, err.Error())
			return "", err
		}
		s.setStep(job, StepCopy, StepActive, "copying "+old+" to "+dst+" — this can take a long time")
		if err := m.ReplicateLocal(ctx, old, dst); err != nil {
			s.setStep(job, StepCopy, StepFailed, err.Error())
			return "", fmt.Errorf("%w — %s is unchanged; check whether a partial %s exists", err, old, dst)
		}
		s.setStep(job, StepCopy, StepDone, "copied "+old+" to "+dst)
	}

	// --- repoint ---
	s.setStep(job, StepRepoint, StepActive, "")
	fields := map[string]any{"attributes": map[string]any{"dtype": "DISK", "path": zvolPrefix + dst}}
	if err := s.cfg.Provisioner.VMUpdateDevice(ctx, device, fields); err != nil {
		s.setStep(job, StepRepoint, StepFailed, err.Error())
		if samePool {
			// The VM still points at the old name: rename back, so it boots.
			if rerr := m.RenameDataset(ctx, dst, old); rerr != nil {
				return "", fmt.Errorf("%w — and the rename back failed (%v): rename %s to %s by hand, or point the disk at %s", err, rerr, dst, old, dst)
			}
			return "", fmt.Errorf("%w — the zvol was renamed back to %s", err, old)
		}
		return "", fmt.Errorf("%w — the copy %s exists and the VM still uses %s; nothing was deleted", err, dst, old)
	}
	s.setStep(job, StepRepoint, StepDone, "the disk now uses "+dst)

	// --- tasks ---
	s.setStep(job, StepTasks, StepActive, "")
	note, err := s.moveTasks(ctx, old, dst)
	if err != nil {
		// The move itself is done; a task problem is a warning.
		s.setStep(job, StepTasks, StepFailed, err.Error())
		note = "WARNING: the snapshot tasks were not updated: " + err.Error()
	} else {
		s.setStep(job, StepTasks, StepDone, note)
	}

	detail := "moved " + old + " to " + dst + "; " + note
	if !samePool {
		detail += "; the old zvol " + old + " is kept — destroy it after the VM boots from the new disk"
	}
	return detail, nil
}

// moveTasks points the snapshot tasks of the old zvol at the new zvol.
// Some tasks covered the old zvol through a parent dataset and do not
// cover the new zvol. moveTasks names these tasks.
func (s *Store) moveTasks(ctx context.Context, old, dst string) (string, error) {
	if s.cfg.Tasks == nil {
		return "no task access; check the snapshot tasks by hand", nil
	}
	tasks, err := s.cfg.Tasks.SnapshotTasks(ctx)
	if err != nil {
		return "", err
	}
	moved, lost := 0, []string{}
	for _, t := range tasks {
		switch {
		case t.Dataset == old:
			spec := t.Spec()
			spec.Dataset = dst
			if err := s.cfg.Tasks.UpdateSnapshotTask(ctx, t.ID, spec); err != nil {
				return "", fmt.Errorf("task %d: %w", t.ID, err)
			}
			moved++
		case t.Covers(old) && !t.Covers(dst):
			lost = append(lost, fmt.Sprintf("%d (%s)", t.ID, t.Dataset))
		}
	}
	note := fmt.Sprintf("%d snapshot task(s) moved with it", moved)
	if len(lost) > 0 {
		note += "; these tasks covered the old path through a parent and do not cover the new one: " + strings.Join(lost, ", ")
	}
	return note, nil
}

// SubmitZvolDestroy destroys a zvol that no VM uses, with its
// snapshots: the old zvol after a move to another pool.
func (s *Store) SubmitZvolDestroy(ctx context.Context, domain, dataset string) (*Job, error) {
	if s.cfg.Mover == nil {
		return nil, ErrMiddlewareOff
	}
	if err := truenas.ValidDatasetName(dataset); err != nil || !strings.Contains(dataset, "/") {
		return nil, fmt.Errorf("%w: %q is not a dataset under a pool", ErrBadMove, dataset)
	}
	// Refuse a zvol that any VM the poller knows still uses.
	for _, vm := range s.cfg.Snapshot().VMs {
		for _, d := range vm.Disks {
			if d.Source == zvolPrefix+dataset {
				return nil, fmt.Errorf("%w: %s still uses %s", ErrBadMove, vm.Domain, dataset)
			}
		}
	}
	info, err := s.cfg.Mover.Dataset(ctx, dataset)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadMove, err)
	}
	if info.Type != "VOLUME" {
		return nil, fmt.Errorf("%w: %s is not a zvol", ErrBadMove, dataset)
	}
	job := &Job{
		ID:        s.cfg.NewID(),
		Domain:    domain,
		Action:    ActionZvolDestroy,
		State:     StatePending,
		Requested: s.cfg.Now(),
	}
	return s.registerProvision(job, func(ctx context.Context) (string, error) {
		if err := s.cfg.Mover.DeleteZvol(ctx, dataset); err != nil {
			return "", err
		}
		return "destroyed " + dataset + " and its snapshots", nil
	})
}
