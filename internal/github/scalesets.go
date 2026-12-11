package github

import (
	"context"
	"fmt"
	"maps"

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
}

// EnsureScaleSets makes one scale set named <host>-<class> exist in the runner group for each class, with the labels
// of the class, and returns the scale set ID of each class. It creates an absent scale set and updates one whose labels differ.
func EnsureScaleSets(ctx context.Context, client ScaleSetClient, group, host string, architecture runner.Architecture, classes []runner.Class) (map[runner.ClassName]int, error) {
	groupID, err := groupID(ctx, client, group)
	if err != nil {
		return nil, err
	}
	ids := make(map[runner.ClassName]int, len(classes))
	for _, class := range classes {
		id, err := ensureOne(ctx, client, groupID, host, architecture, class)
		if err != nil {
			return nil, fmt.Errorf("size class %q: %w", class.Name, err)
		}
		ids[class.Name] = id
	}
	return ids, nil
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

func ensureOne(ctx context.Context, client ScaleSetClient, groupID int, host string, architecture runner.Architecture, class runner.Class) (int, error) {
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
		return 0, fmt.Errorf("get scale set %q: %w", name, err)
	}
	if existing == nil {
		created, err := client.CreateRunnerScaleSet(ctx, desired)
		if err != nil {
			return 0, fmt.Errorf("create scale set %q: %w", name, err)
		}
		return created.ID, nil
	}
	if !sameLabels(existing.Labels, wanted) {
		if _, err := client.UpdateRunnerScaleSet(ctx, existing.ID, desired); err != nil {
			return 0, fmt.Errorf("update scale set %q: %w", name, err)
		}
	}
	return existing.ID, nil
}

// toLabels leaves Type empty: *scaleset.Client sets "System", as the dockerscaleset example does.
func toLabels(names []string) []scaleset.Label {
	labels := make([]scaleset.Label, len(names))
	for i, name := range names {
		labels[i] = scaleset.Label{Name: name}
	}
	return labels
}

// sameLabels compares label names as sets: order and duplicates do not count.
func sameLabels(have []scaleset.Label, want []string) bool {
	haveSet := make(map[string]struct{}, len(have))
	for _, label := range have {
		haveSet[label.Name] = struct{}{}
	}
	wantSet := make(map[string]struct{}, len(want))
	for _, name := range want {
		wantSet[name] = struct{}{}
	}
	return maps.Equal(haveSet, wantSet)
}
