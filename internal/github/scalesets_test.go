package github_test

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/actions/scaleset"

	"github.com/arcorbis/action-runner-scaler/internal/github"
	"github.com/arcorbis/action-runner-scaler/internal/runner"
)

var _ github.ScaleSetClient = (*scaleset.Client)(nil)

func labels(names ...string) []scaleset.Label {
	var out []scaleset.Label
	for _, name := range names {
		out = append(out, scaleset.Label{Name: name})
	}
	return out
}

func typed(names ...string) []scaleset.Label {
	out := labels(names...)
	for i := range out {
		out[i].Type = "System"
	}
	return out
}

// testClasses returns the small, medium and large classes, in that order.
func testClasses(t *testing.T) []runner.Class {
	t.Helper()
	var classes []runner.Class
	for _, name := range []string{"small", "medium", "large"} {
		class, err := runner.LookupClass(name)
		if err != nil {
			t.Fatal(err)
		}
		classes = append(classes, class)
	}
	return classes
}

// idsOf returns the scale set ID of each class.
func idsOf(sets map[runner.ClassName]github.ScaleSet) map[runner.ClassName]int {
	ids := make(map[runner.ClassName]int, len(sets))
	for class, set := range sets {
		ids[class] = set.ID
	}
	return ids
}

// always gives every class the same runner group.
func always(group string) func(runner.ClassName) string {
	return func(runner.ClassName) string { return group }
}

func TestEnsurePutsEachClassInItsRunnerGroup(t *testing.T) {
	fake := &fakeClient{groups: map[string]int{"homelab": 7, "one-repository": 9}}
	groupOf := func(class runner.ClassName) string {
		if class == "medium" {
			return "one-repository"
		}
		return "homelab"
	}
	if _, err := github.EnsureScaleSets(context.Background(), fake, groupOf, "host1", runner.ARM64, testClasses(t)); err != nil {
		t.Fatal(err)
	}
	got := make(map[string]int)
	for _, created := range fake.creates {
		got[created.Name] = created.RunnerGroupID
	}
	if want := map[string]int{"host1-small": 7, "host1-medium": 9, "host1-large": 7}; !maps.Equal(got, want) {
		t.Fatalf("groups = %v, want %v", got, want)
	}
}

func TestEnsureCreatesNothingWhenOneRunnerGroupIsUnknown(t *testing.T) {
	fake := &fakeClient{groups: map[string]int{"homelab": 7}}
	groupOf := func(class runner.ClassName) string {
		if class == "large" {
			return "missing"
		}
		return "homelab"
	}
	_, err := github.EnsureScaleSets(context.Background(), fake, groupOf, "host1", runner.ARM64, testClasses(t))
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("EnsureScaleSets error = %v, want one naming the group", err)
	}
	if len(fake.creates) != 0 {
		t.Fatalf("creates = %+v, want none", fake.creates)
	}
}

func TestEnsureCreatesAbsentScaleSets(t *testing.T) {
	fake := &fakeClient{groups: map[string]int{"homelab": 7}}
	ids, err := github.EnsureScaleSets(context.Background(), fake, always("homelab"), "host1", runner.ARM64, testClasses(t))
	if err != nil {
		t.Fatal(err)
	}
	want := []scaleset.RunnerScaleSet{
		{Name: "host1-small", RunnerGroupID: 7, Labels: labels("self-hosted", "Linux", "ARM64", "small"), RunnerSetting: scaleset.RunnerSetting{DisableUpdate: true}},
		{Name: "host1-medium", RunnerGroupID: 7, Labels: labels("self-hosted", "Linux", "ARM64", "medium"), RunnerSetting: scaleset.RunnerSetting{DisableUpdate: true}},
		{Name: "host1-large", RunnerGroupID: 7, Labels: labels("self-hosted", "Linux", "ARM64", "large"), RunnerSetting: scaleset.RunnerSetting{DisableUpdate: true}},
	}
	if !reflect.DeepEqual(fake.creates, want) {
		t.Fatalf("creates = %+v, want %+v", fake.creates, want)
	}
	if len(fake.updates) != 0 {
		t.Fatalf("updates = %+v, want none", fake.updates)
	}
	wantIDs := map[runner.ClassName]int{"small": 101, "medium": 102, "large": 103}
	if !maps.Equal(idsOf(ids), wantIDs) {
		t.Fatalf("ids = %v, want %v", ids, wantIDs)
	}
	for _, get := range fake.gets {
		if get.groupID != 7 {
			t.Fatalf("lookup %+v, want group 7", get)
		}
	}
}

func TestEnsureReusesAScaleSetWithTheSameLabelsInAnyOrder(t *testing.T) {
	fake := &fakeClient{
		groups: map[string]int{"homelab": 7},
		existing: map[string]*scaleset.RunnerScaleSet{
			"host1-small":  {ID: 11, Name: "host1-small", Labels: typed("ARM64", "small", "Linux", "self-hosted", "small")},
			"host1-medium": {ID: 12, Name: "host1-medium", Labels: typed("medium", "Linux", "ARM64", "self-hosted")},
			"host1-large":  {ID: 13, Name: "host1-large", Labels: typed("self-hosted", "Linux", "large", "ARM64")},
		},
	}
	ids, err := github.EnsureScaleSets(context.Background(), fake, always("homelab"), "host1", runner.ARM64, testClasses(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.creates) != 0 || len(fake.updates) != 0 {
		t.Fatalf("creates = %+v, updates = %+v, want none", fake.creates, fake.updates)
	}
	wantIDs := map[runner.ClassName]int{"small": 11, "medium": 12, "large": 13}
	if !maps.Equal(idsOf(ids), wantIDs) {
		t.Fatalf("ids = %v, want %v", ids, wantIDs)
	}
}

func TestEnsureReusesAScaleSetWhoseLabelsDifferOnlyInCase(t *testing.T) {
	fake := &fakeClient{
		groups:   map[string]int{"homelab": 7},
		existing: map[string]*scaleset.RunnerScaleSet{"host1-small": {ID: 11, Name: "host1-small", Labels: typed("Self-Hosted", "linux", "arm64", "SMALL")}},
	}
	small, err := runner.LookupClass("small")
	if err != nil {
		t.Fatal(err)
	}
	sets, err := github.EnsureScaleSets(context.Background(), fake, always("homelab"), "host1", runner.ARM64, []runner.Class{small})
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.creates) != 0 || len(fake.updates) != 0 || len(fake.deletes) != 0 {
		t.Fatalf("creates = %+v, updates = %+v, deletes = %v, want none", fake.creates, fake.updates, fake.deletes)
	}
	if sets["small"].ID != 11 || sets["small"].Name != "host1-small" {
		t.Fatalf("scale set = %+v, want host1-small with ID 11", sets["small"])
	}
}

func TestEnsureCreatesAgainAScaleSetWhoseLabelsTheUpdateKept(t *testing.T) {
	fake := &fakeClient{
		groups:     map[string]int{"homelab": 7},
		existing:   map[string]*scaleset.RunnerScaleSet{"host1-small": {ID: 11, Name: "host1-small", Labels: typed("small", "linux", "ARM64")}},
		keepLabels: true,
	}
	small, err := runner.LookupClass("small")
	if err != nil {
		t.Fatal(err)
	}
	sets, err := github.EnsureScaleSets(context.Background(), fake, always("homelab"), "host1", runner.ARM64, []runner.Class{small})
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.updates) != 1 {
		t.Fatalf("updates = %+v, want one", fake.updates)
	}
	if !reflect.DeepEqual(fake.deletes, []int{11}) {
		t.Fatalf("deletes = %v, want [11]", fake.deletes)
	}
	want := []scaleset.RunnerScaleSet{{Name: "host1-small", RunnerGroupID: 7, Labels: labels("self-hosted", "Linux", "ARM64", "small"), RunnerSetting: scaleset.RunnerSetting{DisableUpdate: true}}}
	if !reflect.DeepEqual(fake.creates, want) {
		t.Fatalf("creates = %+v, want %+v", fake.creates, want)
	}
	wantSet := github.ScaleSet{ID: 101, Name: "host1-small", Labels: []string{"self-hosted", "Linux", "ARM64", "small"}, ReplacedLabels: []string{"small", "linux", "ARM64"}}
	if !reflect.DeepEqual(sets["small"], wantSet) {
		t.Fatalf("scale set = %+v, want %+v", sets["small"], wantSet)
	}
}

func TestEnsureNamesTheClassWhoseDeleteFails(t *testing.T) {
	cause := errors.New("runners still registered")
	fake := &fakeClient{
		groups:     map[string]int{"homelab": 7},
		existing:   map[string]*scaleset.RunnerScaleSet{"host1-medium": {ID: 12, Name: "host1-medium", Labels: typed("medium")}},
		keepLabels: true,
		deleteErr:  cause,
	}
	_, err := github.EnsureScaleSets(context.Background(), fake, always("homelab"), "host1", runner.ARM64, testClasses(t)[1:2])
	if err == nil || !strings.Contains(err.Error(), `size class "medium"`) || !errors.Is(err, cause) {
		t.Fatalf("error = %v, want one naming medium and wrapping the cause", err)
	}
	if len(fake.creates) != 0 {
		t.Fatalf("creates = %+v, want none after a failed delete", fake.creates)
	}
}

func TestEnsureRefusesAScaleSetCreatedWithoutAWantedLabel(t *testing.T) {
	fake := &fakeClient{groups: map[string]int{"homelab": 7}, dropOnCreate: "self-hosted"}
	_, err := github.EnsureScaleSets(context.Background(), fake, always("homelab"), "host1", runner.ARM64, testClasses(t)[:1])
	if err == nil || !strings.Contains(err.Error(), `size class "small"`) || !strings.Contains(err.Error(), "self-hosted") {
		t.Fatalf("error = %v, want one naming small and the dropped label", err)
	}
}

func TestEnsureUpdatesAScaleSetWithOtherLabels(t *testing.T) {
	cases := []struct {
		name     string
		existing []scaleset.Label
	}{
		{"another architecture", typed("self-hosted", "Linux", "X64", "small")},
		{"a missing label", typed("self-hosted", "Linux", "small")},
		{"an extra label", typed("self-hosted", "Linux", "ARM64", "small", "gpu")},
		{"another class", typed("self-hosted", "Linux", "ARM64", "medium")},
		{"the labels of v1.2.0", typed("small", "linux", "ARM64")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake := &fakeClient{
				groups:   map[string]int{"homelab": 7},
				existing: map[string]*scaleset.RunnerScaleSet{"host1-small": {ID: 11, Name: "host1-small", Labels: c.existing}},
			}
			small, err := runner.LookupClass("small")
			if err != nil {
				t.Fatal(err)
			}
			ids, err := github.EnsureScaleSets(context.Background(), fake, always("homelab"), "host1", runner.ARM64, []runner.Class{small})
			if err != nil {
				t.Fatal(err)
			}
			if len(fake.creates) != 0 || len(fake.deletes) != 0 {
				t.Fatalf("creates = %+v, deletes = %v, want none", fake.creates, fake.deletes)
			}
			want := []updateCall{{11, scaleset.RunnerScaleSet{Name: "host1-small", RunnerGroupID: 7, Labels: labels("self-hosted", "Linux", "ARM64", "small"), RunnerSetting: scaleset.RunnerSetting{DisableUpdate: true}}}}
			if !reflect.DeepEqual(fake.updates, want) {
				t.Fatalf("updates = %+v, want %+v", fake.updates, want)
			}
			if ids["small"].ID != 11 || ids["small"].ReplacedLabels != nil {
				t.Fatalf("ids = %v, want small = 11", ids)
			}
		})
	}
}

func TestEnsureNamesTheUnknownRunnerGroup(t *testing.T) {
	fake := &fakeClient{groups: map[string]int{"homelab": 7}}
	_, err := github.EnsureScaleSets(context.Background(), fake, always("missing"), "host1", runner.ARM64, testClasses(t))
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("error = %v, want one naming the group", err)
	}
	if len(fake.creates) != 0 || len(fake.gets) != 0 {
		t.Fatalf("calls after the group failed: gets %+v, creates %+v", fake.gets, fake.creates)
	}
}

func TestEnsureTheDefaultGroupIsGroupOne(t *testing.T) {
	fake := &fakeClient{}
	if _, err := github.EnsureScaleSets(context.Background(), fake, always(scaleset.DefaultRunnerGroup), "host1", runner.X64, testClasses(t)[:1]); err != nil {
		t.Fatal(err)
	}
	if len(fake.groupLookup) != 0 {
		t.Fatalf("group lookups = %v, want none for the default group", fake.groupLookup)
	}
	if len(fake.creates) != 1 || fake.creates[0].RunnerGroupID != 1 {
		t.Fatalf("creates = %+v, want one in group 1", fake.creates)
	}
}

func TestEnsureNamesTheClassWhoseCreateFails(t *testing.T) {
	cause := errors.New("service unavailable")
	fake := &fakeClient{
		groups:    map[string]int{"homelab": 7},
		createErr: map[string]error{"host1-medium": cause},
	}
	_, err := github.EnsureScaleSets(context.Background(), fake, always("homelab"), "host1", runner.ARM64, testClasses(t))
	if err == nil || !strings.Contains(err.Error(), `size class "medium"`) || !errors.Is(err, cause) {
		t.Fatalf("error = %v, want one naming medium and wrapping the cause", err)
	}
}

func TestEnsureNamesTheClassWhoseUpdateFails(t *testing.T) {
	cause := errors.New("conflict")
	fake := &fakeClient{
		groups:    map[string]int{"homelab": 7},
		existing:  map[string]*scaleset.RunnerScaleSet{"host1-large": {ID: 13, Labels: typed("large")}},
		updateErr: cause,
	}
	_, err := github.EnsureScaleSets(context.Background(), fake, always("homelab"), "host1", runner.ARM64, testClasses(t)[2:])
	if err == nil || !strings.Contains(err.Error(), `size class "large"`) || !errors.Is(err, cause) {
		t.Fatalf("error = %v, want one naming large and wrapping the cause", err)
	}
}

func TestEnsureNamesTheClassWhoseLookupFails(t *testing.T) {
	cause := errors.New("multiple runner scale sets found")
	fake := &fakeClient{groups: map[string]int{"homelab": 7}, getErr: cause}
	_, err := github.EnsureScaleSets(context.Background(), fake, always("homelab"), "host1", runner.ARM64, testClasses(t))
	if err == nil || !strings.Contains(err.Error(), `size class "small"`) || !errors.Is(err, cause) {
		t.Fatalf("error = %v, want one naming small and wrapping the cause", err)
	}
	if len(fake.creates) != 0 {
		t.Fatalf("creates = %+v, want none after a failed lookup", fake.creates)
	}
}

func TestEnsureRejectsAnEmptyRunnerGroupAnswer(t *testing.T) {
	fake := &fakeClient{groups: map[string]int{"homelab": 7}, nilGroup: true}
	_, err := github.EnsureScaleSets(context.Background(), fake, always("homelab"), "host1", runner.ARM64, testClasses(t))
	if err == nil || !strings.Contains(err.Error(), "homelab") {
		t.Fatalf("error = %v, want one naming the group", err)
	}
}

type updateCall struct {
	id       int
	scaleSet scaleset.RunnerScaleSet
}

type fakeClient struct {
	groups    map[string]int
	existing  map[string]*scaleset.RunnerScaleSet
	createErr map[string]error
	updateErr error
	deleteErr error
	// keepLabels makes an update answer the labels the scale set had, as GitHub does (actions/scaleset#140).
	keepLabels bool
	// dropOnCreate is a label that a create leaves out of the scale set.
	dropOnCreate string
	deletes      []int
	getErr       error
	nilGroup     bool
	groupLookup  []string
	gets         []getCall
	creates      []scaleset.RunnerScaleSet
	updates      []updateCall
	nextID       int
}

type getCall struct {
	groupID int
	name    string
}

func (f *fakeClient) GetRunnerGroupByName(_ context.Context, name string) (*scaleset.RunnerGroup, error) {
	f.groupLookup = append(f.groupLookup, name)
	if f.nilGroup {
		return nil, nil
	}
	id, ok := f.groups[name]
	if !ok {
		return nil, errors.New("no runner group found with that name")
	}
	return &scaleset.RunnerGroup{ID: id, Name: name}, nil
}

func (f *fakeClient) GetRunnerScaleSet(_ context.Context, groupID int, name string) (*scaleset.RunnerScaleSet, error) {
	f.gets = append(f.gets, getCall{groupID, name})
	if f.getErr != nil {
		return nil, f.getErr
	}
	return f.existing[name], nil
}

func (f *fakeClient) CreateRunnerScaleSet(_ context.Context, scaleSet *scaleset.RunnerScaleSet) (*scaleset.RunnerScaleSet, error) {
	f.creates = append(f.creates, *scaleSet)
	if err := f.createErr[scaleSet.Name]; err != nil {
		return nil, err
	}
	f.nextID++
	created := *scaleSet
	created.ID = 100 + f.nextID
	created.Labels = nil
	for _, label := range scaleSet.Labels {
		if label.Name != f.dropOnCreate {
			created.Labels = append(created.Labels, label)
		}
	}
	return &created, nil
}

func (f *fakeClient) DeleteRunnerScaleSet(_ context.Context, id int) error {
	f.deletes = append(f.deletes, id)
	return f.deleteErr
}

func (f *fakeClient) UpdateRunnerScaleSet(_ context.Context, id int, scaleSet *scaleset.RunnerScaleSet) (*scaleset.RunnerScaleSet, error) {
	f.updates = append(f.updates, updateCall{id, *scaleSet})
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	updated := *scaleSet
	updated.ID = id
	if f.keepLabels {
		for _, existing := range f.existing {
			if existing.ID == id {
				updated.Labels = existing.Labels
			}
		}
	}
	return &updated, nil
}
