package scalesets

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/actions/scaleset"

	"github.com/arcorbis/action-runner-scaler/internal/sizeclass"
)

var _ Client = (*scaleset.Client)(nil)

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

func TestEnsureCreatesAbsentScaleSets(t *testing.T) {
	fake := &fakeClient{groups: map[string]int{"homelab": 7}}
	ids, err := Ensure(context.Background(), fake, "homelab", "host1", sizeclass.ARM64, sizeclass.All())
	if err != nil {
		t.Fatal(err)
	}
	want := []scaleset.RunnerScaleSet{
		{Name: "host1-small", RunnerGroupID: 7, Labels: labels("small", "linux", "ARM64"), RunnerSetting: scaleset.RunnerSetting{DisableUpdate: true}},
		{Name: "host1-medium", RunnerGroupID: 7, Labels: labels("medium", "linux", "ARM64"), RunnerSetting: scaleset.RunnerSetting{DisableUpdate: true}},
		{Name: "host1-large", RunnerGroupID: 7, Labels: labels("large", "linux", "ARM64"), RunnerSetting: scaleset.RunnerSetting{DisableUpdate: true}},
	}
	if !reflect.DeepEqual(fake.creates, want) {
		t.Fatalf("creates = %+v, want %+v", fake.creates, want)
	}
	if len(fake.updates) != 0 {
		t.Fatalf("updates = %+v, want none", fake.updates)
	}
	wantIDs := map[sizeclass.Name]int{"small": 101, "medium": 102, "large": 103}
	if !maps.Equal(ids, wantIDs) {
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
			"host1-small":  {ID: 11, Name: "host1-small", Labels: typed("ARM64", "small", "linux", "small")},
			"host1-medium": {ID: 12, Name: "host1-medium", Labels: typed("medium", "linux", "ARM64")},
			"host1-large":  {ID: 13, Name: "host1-large", Labels: typed("linux", "large", "ARM64")},
		},
	}
	ids, err := Ensure(context.Background(), fake, "homelab", "host1", sizeclass.ARM64, sizeclass.All())
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.creates) != 0 || len(fake.updates) != 0 {
		t.Fatalf("creates = %+v, updates = %+v, want none", fake.creates, fake.updates)
	}
	wantIDs := map[sizeclass.Name]int{"small": 11, "medium": 12, "large": 13}
	if !maps.Equal(ids, wantIDs) {
		t.Fatalf("ids = %v, want %v", ids, wantIDs)
	}
}

func TestEnsureUpdatesAScaleSetWithOtherLabels(t *testing.T) {
	cases := []struct {
		name     string
		existing []scaleset.Label
	}{
		{"another architecture", typed("small", "linux", "X64")},
		{"a missing label", typed("small", "linux")},
		{"an extra label", typed("small", "linux", "ARM64", "gpu")},
		{"another class", typed("medium", "linux", "ARM64")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake := &fakeClient{
				groups:   map[string]int{"homelab": 7},
				existing: map[string]*scaleset.RunnerScaleSet{"host1-small": {ID: 11, Name: "host1-small", Labels: c.existing}},
			}
			small, err := sizeclass.Lookup("small")
			if err != nil {
				t.Fatal(err)
			}
			ids, err := Ensure(context.Background(), fake, "homelab", "host1", sizeclass.ARM64, []sizeclass.Class{small})
			if err != nil {
				t.Fatal(err)
			}
			if len(fake.creates) != 0 {
				t.Fatalf("creates = %+v, want none", fake.creates)
			}
			want := []updateCall{{11, scaleset.RunnerScaleSet{Name: "host1-small", RunnerGroupID: 7, Labels: labels("small", "linux", "ARM64"), RunnerSetting: scaleset.RunnerSetting{DisableUpdate: true}}}}
			if !reflect.DeepEqual(fake.updates, want) {
				t.Fatalf("updates = %+v, want %+v", fake.updates, want)
			}
			if ids["small"] != 11 {
				t.Fatalf("ids = %v, want small = 11", ids)
			}
		})
	}
}

func TestEnsureNamesTheUnknownRunnerGroup(t *testing.T) {
	fake := &fakeClient{groups: map[string]int{"homelab": 7}}
	_, err := Ensure(context.Background(), fake, "missing", "host1", sizeclass.ARM64, sizeclass.All())
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("error = %v, want one naming the group", err)
	}
	if len(fake.creates) != 0 || len(fake.gets) != 0 {
		t.Fatalf("calls after the group failed: gets %+v, creates %+v", fake.gets, fake.creates)
	}
}

func TestEnsureTheDefaultGroupIsGroupOne(t *testing.T) {
	fake := &fakeClient{}
	if _, err := Ensure(context.Background(), fake, scaleset.DefaultRunnerGroup, "host1", sizeclass.X64, sizeclass.All()[:1]); err != nil {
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
	_, err := Ensure(context.Background(), fake, "homelab", "host1", sizeclass.ARM64, sizeclass.All())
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
	_, err := Ensure(context.Background(), fake, "homelab", "host1", sizeclass.ARM64, sizeclass.All()[2:])
	if err == nil || !strings.Contains(err.Error(), `size class "large"`) || !errors.Is(err, cause) {
		t.Fatalf("error = %v, want one naming large and wrapping the cause", err)
	}
}

func TestEnsureNamesTheClassWhoseLookupFails(t *testing.T) {
	cause := errors.New("multiple runner scale sets found")
	fake := &fakeClient{groups: map[string]int{"homelab": 7}, getErr: cause}
	_, err := Ensure(context.Background(), fake, "homelab", "host1", sizeclass.ARM64, sizeclass.All())
	if err == nil || !strings.Contains(err.Error(), `size class "small"`) || !errors.Is(err, cause) {
		t.Fatalf("error = %v, want one naming small and wrapping the cause", err)
	}
	if len(fake.creates) != 0 {
		t.Fatalf("creates = %+v, want none after a failed lookup", fake.creates)
	}
}

func TestEnsureRejectsAnEmptyRunnerGroupAnswer(t *testing.T) {
	fake := &fakeClient{groups: map[string]int{"homelab": 7}, nilGroup: true}
	_, err := Ensure(context.Background(), fake, "homelab", "host1", sizeclass.ARM64, sizeclass.All())
	if err == nil || !strings.Contains(err.Error(), "homelab") {
		t.Fatalf("error = %v, want one naming the group", err)
	}
}
