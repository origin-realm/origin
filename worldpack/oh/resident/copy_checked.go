package resident

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/rules"
	"github.com/origin-realm/origin/worldpack/timeline"
)

// copyChecked copies the verified resident-material closure into prepared
// staging volume roots. A continuation copies its read-only proof to the
// separate parentDst root, never into the current volume.
func copyChecked(ctx context.Context, dir string, s oh.Snapshot, dst, parentDst string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, continued := s.Continuation()
	if continued != (parentDst != "") {
		return errors.New("The resident material copy must match the destination of the bound parent ledger")
	}
	roots := []string{dir, dst}
	current := materialCapture{refs: make(map[oh.Ref]bool)}
	parent := materialCapture{refs: make(map[oh.Ref]bool)}
	if continued {
		roots = append(roots, s.ParentDir(), parentDst)
	}
	if err := checkDistinctCopyRoots(roots); err != nil {
		return err
	}
	if err := checkPortableMaterial(ctx, dir, s, &current, &parent); err != nil {
		return err
	}
	if err := current.publish(ctx, dst); err != nil {
		return err
	}
	return parent.publish(ctx, parentDst)
}

// For a target recheck, nil maps make the same strict check verify the
// attachments without collecting them for another transfer.
func checkPortableMaterial(ctx context.Context, dir string, s oh.Snapshot, current, parent *materialCapture) error {
	if _, continued := s.Continuation(); continued {
		current.openParent = parent.open
		if current.review != nil {
			current.review.continued = true
		}
	}
	_, err := check(ctx, dir, s, current)
	return err
}

// ReadPortableMaterial verifies a carried material book and its explicitly
// mounted parent, without copying either or opening a writable archive.
// A nonempty task selects just that verified detail for the caller.
func ReadPortableMaterial(ctx context.Context, ledger *oh.Ledger, task string) (oh.Snapshot, Detail, error) {
	current := materialCapture{selectTask: task}
	s, err := readPortableMaterial(ctx, ledger, &current)
	if err != nil {
		return oh.Snapshot{}, Detail{}, err
	}
	return s, current.selected, ctx.Err()
}

// PortablePendingMaterial describes the exact bytes of a current pending
// submission in the local volume, without retaining those bytes.
type PortablePendingMaterial struct {
	SubmissionRef oh.Ref
	OriginalBytes int
	BodyBytes     int
}

// ReadPortablePending verifies the same portable closure as ReadPortableMaterial.
// The result contains only the local volume's pending material, by exact task ID.
func ReadPortablePending(ctx context.Context, ledger *oh.Ledger) (oh.Snapshot, map[string]PortablePendingMaterial, error) {
	current := materialCapture{pending: make(map[string]PortablePendingMaterial)}
	s, err := readPortableMaterial(ctx, ledger, &current)
	if err != nil {
		return oh.Snapshot{}, nil, err
	}
	if err := ctx.Err(); err != nil {
		return oh.Snapshot{}, nil, err
	}
	return s, current.pending, nil
}

func readPortableMaterial(ctx context.Context, ledger *oh.Ledger, current *materialCapture) (oh.Snapshot, error) {
	if ledger == nil {
		return oh.Snapshot{}, errors.New("Specify a material ledger to read the bundle")
	}
	if err := ctx.Err(); err != nil {
		return oh.Snapshot{}, err
	}
	s, err := ledger.ReplayForCopy()
	if err != nil {
		return oh.Snapshot{}, err
	}
	dir := ledger.Directory()
	if err := checkPortableMaterialVolume(dir, s); err != nil {
		return oh.Snapshot{}, err
	}
	if err := checkPortableMaterial(ctx, dir, s, current, &materialCapture{}); err != nil {
		return oh.Snapshot{}, err
	}
	return s, nil
}

func checkDistinctCopyRoots(roots []string) error {
	var seen []os.FileInfo
	for _, dir := range roots {
		if dir == "" {
			return errors.New("A ledger directory is missing from the resident material copy request")
		}
		if err := timeline.CheckPortableDirectory(dir); err != nil {
			return err
		}
		info, err := os.Stat(dir)
		if err != nil {
			return err
		}
		for _, earlier := range seen {
			if os.SameFile(info, earlier) {
				return errors.New("The source, parent ledger, and destination must be different directories")
			}
		}
		seen = append(seen, info)
	}
	return nil
}

// Only successful hash-checked reads through the audit are registered. Keep
// refs, not potentially large object bodies; publishing rechecks exact bytes
// at those refs and cannot pick up new or unrelated archive content.
type materialCapture struct {
	dir        string
	refs       map[oh.Ref]bool // true only if every read used the typed metadata path
	openParent archiveOpener
	selectTask string
	selected   Detail
	pending    map[string]PortablePendingMaterial
	review     *portableReviewCapture
}

func (c *materialCapture) collectDetail(detail Detail, comparison *PortableReviewComparison) error {
	task := detail.Task
	if c.review != nil {
		c.review.collectDetail(detail).Comparison = comparison
	}
	if c.selectTask == task.Task {
		c.selected = detail
	}
	if c.pending == nil || task.Status != oh.Pending || task.Question.Material == "" {
		return nil
	}
	if _, duplicate := c.pending[task.Task]; duplicate || task.Ticket == "" || detail.Submission == nil {
		return errors.New("The pending material question row does not match the current submission ticket")
	}
	c.pending[task.Task] = PortablePendingMaterial{
		SubmissionRef: task.Ticket,
		OriginalBytes: len(detail.Original),
		BodyBytes:     len(detail.Body),
	}
	return nil
}

func (c *materialCapture) open(dir string) (Archive, error) {
	if err := timeline.CheckPortableDirectory(filepath.Join(dir, "materials", "resident")); err != nil {
		return Archive{}, err
	}
	a, err := Open(dir)
	if err != nil {
		return Archive{}, err
	}
	c.dir, a.capture = dir, c
	return a, nil
}

func (c *materialCapture) openObject(ctx context.Context, ref oh.Ref) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !rules.ValidRef(ref) {
		return nil, errors.New("Invalid resident material fingerprint")
	}
	return timeline.OpenPortableFile(c.dir, filepath.Join("materials", "resident", string(ref)))
}

func (c *materialCapture) record(ref oh.Ref, metadata bool) {
	if c.refs == nil {
		return
	}
	if earlier, ok := c.refs[ref]; ok {
		metadata = metadata && earlier
	}
	c.refs[ref] = metadata
}

func (c *materialCapture) publish(ctx context.Context, dst string) error {
	if len(c.refs) == 0 {
		return nil
	}
	materials := filepath.Join(dst, "materials")
	if err := timeline.CheckPortableDirectory(materials); err != nil {
		return err
	}
	target := filepath.Join(materials, "resident")
	if err := os.Mkdir(target, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if err := timeline.CheckPortableDirectory(target); err != nil {
		return err
	}
	destination, err := Open(dst)
	if err != nil {
		return err
	}
	source := Archive{capture: &materialCapture{dir: c.dir}}
	for _, ref := range slices.Sorted(maps.Keys(c.refs)) {
		raw, err := source.Raw(ctx, ref)
		if err != nil {
			return err
		}
		put := destination.Put
		if c.refs[ref] {
			put = destination.putWorkMetadataBytes
		}
		if _, err := put(ctx, raw); err != nil {
			return fmt.Errorf("Could not copy resident material %s: %w", ref, err)
		}
	}
	return nil
}
