package scalesets

import (
	"context"
	"errors"

	"github.com/actions/scaleset"
)

type updateCall struct {
	id       int
	scaleSet scaleset.RunnerScaleSet
}

type fakeClient struct {
	groups      map[string]int
	existing    map[string]*scaleset.RunnerScaleSet
	createErr   map[string]error
	updateErr   error
	getErr      error
	nilGroup    bool
	groupLookup []string
	gets        []getCall
	creates     []scaleset.RunnerScaleSet
	updates     []updateCall
	nextID      int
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
	return &created, nil
}

func (f *fakeClient) UpdateRunnerScaleSet(_ context.Context, id int, scaleSet *scaleset.RunnerScaleSet) (*scaleset.RunnerScaleSet, error) {
	f.updates = append(f.updates, updateCall{id, *scaleSet})
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	updated := *scaleSet
	updated.ID = id
	return &updated, nil
}
