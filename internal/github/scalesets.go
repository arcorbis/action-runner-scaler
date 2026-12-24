package github

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/actions/scaleset"

	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

// defaultGroupID is the ID of the default runner group, which the service does not look up by name.
const defaultGroupID = 1

// ScaleSetClient manages scale sets. *scaleset.Client satisfies it.
type ScaleSetClient interface {
	GetRunnerGroupByName(ctx context.Context, runnerGroup string) (*scaleset.RunnerGroup, error)
	GetRunnerScaleSet(ctx context.Context, runnerGroupID int, runnerScaleSetName string) (*scaleset.RunnerScaleSet, error)
	CreateRunnerScaleSet(ctx context.Context, runnerScaleSet *scaleset.RunnerScaleSet) (*scaleset.RunnerScaleSet, error)
	UpdateRunnerScaleSet(ctx context.Context, runnerScaleSetID int, runnerScaleSet *scaleset.RunnerScaleSet) (*scaleset.RunnerScaleSet, error)
	DeleteRunnerScaleSet(ctx context.Context, runnerScaleSetID int) error
}

// ScaleSet is the scale set that serves one class, as GitHub holds it.
type ScaleSet struct {
	ID     int
	Name   string
	Labels []string
	// ReplacedLabels holds the labels of a scale set that was deleted and created again, because GitHub answered an
	// update without changing its labels (actions/scaleset#140). Nil when no scale set was replaced.
	ReplacedLabels []string
}

// EnsureScaleSets makes one scale set named <host>-<class> exist for each class, in the runner group that groupOf gives, with
// the labels of the class, and returns the scale set of each class. It creates an absent scale set and updates one whose labels
// differ. When GitHub keeps the old labels after the update, it deletes the scale set and creates it again.
func EnsureScaleSets(ctx context.Context, client ScaleSetClient, groupOf func(runner.ClassName) string, host string, architecture runner.Architecture, classes []runner.Class) (map[runner.ClassName]ScaleSet, error) {
	groupIDs := make(map[string]int)
	for _, class := range classes {
		group := groupOf(class.Name)
		if _, known := groupIDs[group]; known {
			continue
		}
		id, err := groupID(ctx, client, group)
		if err != nil {
			return nil, err
		}
		groupIDs[group] = id
	}
	sets := make(map[runner.ClassName]ScaleSet, len(classes))
	for _, class := range classes {
		set, err := ensureOne(ctx, client, groupIDs[groupOf(class.Name)], host, architecture, class)
		if err != nil {
			return nil, fmt.Errorf("size class %q: %w", class.Name, err)
		}
		sets[class.Name] = set
	}
	return sets, nil
}

func groupID(ctx context.Context, client ScaleSetClient, group string) (int, error) {
	if group == scaleset.DefaultRunnerGroup {
		return defaultGroupID, nil
	}
	found, err := client.GetRunnerGroupByName(ctx, group)
	if err != nil {
		return 0, fmt.Errorf("runner group %q: %w", group, err)
	}
	if found == nil {
		return 0, fmt.Errorf("runner group %q: not found", group)
	}
	return found.ID, nil
}

func ensureOne(ctx context.Context, client ScaleSetClient, groupID int, host string, architecture runner.Architecture, class runner.Class) (ScaleSet, error) {
	name := host + "-" + string(class.Name)
	wanted := class.Labels(architecture)
	desired := &scaleset.RunnerScaleSet{
		Name:          name,
		RunnerGroupID: groupID,
		Labels:        toLabels(wanted),
		RunnerSetting: scaleset.RunnerSetting{DisableUpdate: true},
	}
	existing, err := client.GetRunnerScaleSet(ctx, groupID, name)
	if err != nil {
		return ScaleSet{}, fmt.Errorf("get scale set %q: %w", name, err)
	}
	if existing == nil {
		return create(ctx, client, desired, wanted)
	}
	if sameLabels(existing.Labels, wanted) {
		return ScaleSet{ID: existing.ID, Name: name, Labels: labelNames(existing.Labels)}, nil
	}
	updated, err := client.UpdateRunnerScaleSet(ctx, existing.ID, desired)
	if err != nil {
		return ScaleSet{}, fmt.Errorf("update scale set %q: %w", name, err)
	}
	if updated != nil && sameLabels(updated.Labels, wanted) {
		return ScaleSet{ID: existing.ID, Name: name, Labels: labelNames(updated.Labels)}, nil
	}
	if err := client.DeleteRunnerScaleSet(ctx, existing.ID); err != nil {
		return ScaleSet{}, fmt.Errorf("delete scale set %q, whose labels the update did not change: %w", name, err)
	}
	set, err := create(ctx, client, desired, wanted)
	if err != nil {
		return ScaleSet{}, err
	}
	set.ReplacedLabels = labelNames(existing.Labels)
	return set, nil
}

// create creates the scale set and fails when GitHub holds other labels than the wanted ones.
func create(ctx context.Context, client ScaleSetClient, desired *scaleset.RunnerScaleSet, wanted []string) (ScaleSet, error) {
	created, err := client.CreateRunnerScaleSet(ctx, desired)
	if err != nil {
		return ScaleSet{}, fmt.Errorf("create scale set %q: %w", desired.Name, err)
	}
	if !sameLabels(created.Labels, wanted) {
		return ScaleSet{}, fmt.Errorf("scale set %q holds the labels %v, not %v", desired.Name, labelNames(created.Labels), wanted)
	}
	return ScaleSet{ID: created.ID, Name: desired.Name, Labels: labelNames(created.Labels)}, nil
}

func labelNames(labels []scaleset.Label) []string {
	names := make([]string, len(labels))
	for i, label := range labels {
		names[i] = label.Name
	}
	return names
}

// toLabels leaves Type empty: *scaleset.Client sets "System", as the dockerscaleset example does.
func toLabels(names []string) []scaleset.Label {
	labels := make([]scaleset.Label, len(names))
	for i, name := range names {
		labels[i] = scaleset.Label{Name: name}
	}
	return labels
}

// sameLabels compares label names as sets, as GitHub matches them: order, duplicates and case do not count.
func sameLabels(have []scaleset.Label, want []string) bool {
	haveSet := make(map[string]struct{}, len(have))
	for _, label := range have {
		haveSet[strings.ToLower(label.Name)] = struct{}{}
	}
	wantSet := make(map[string]struct{}, len(want))
	for _, name := range want {
		wantSet[strings.ToLower(name)] = struct{}{}
	}
	return maps.Equal(haveSet, wantSet)
}
