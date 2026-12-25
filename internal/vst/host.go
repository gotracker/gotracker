package vst

import (
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/gotracker/playback/filter"
	"github.com/gotracker/playback/plugin"
)

type resolver struct {
	approval Approval
	rate     int
	offline  bool
	err      error
}

var errVST2Unavailable = errors.New("native VST2 support not built: requires Windows amd64 and -tags vst2")

var instantiate func(approval Approval, rate int, offline bool) (plugin.VST2Instance, error)

func (host *resolver) ResolveVST2(id plugin.VST2Identity) (func() (plugin.VST2Instance, error), bool) {
	if host.approval.ID == 0 || host.approval.ID != binary.LittleEndian.Uint32(id.Unique[:]) || host.approval.Shell != id.Shell {
		host.err = fmt.Errorf("saved VST2 ID or shell does not match approved plugin %#x", host.approval.ID)
		return nil, false
	}

	return func() (plugin.VST2Instance, error) {
		if _, err := host.approval.verify(); err != nil {
			host.err = err
			return nil, err
		}

		instance, err := instantiate(host.approval, host.rate, host.offline)
		host.err = err
		return instance, err
	}, true
}

func Open(approval Approval, saved *filter.SavedPlugin, mix *filter.SlotMix, rate int, offline bool) (plugin.Processor, error) {
	return OpenWithClock(approval, saved, mix, rate, offline, nil)
}

func OpenWithClock(approval Approval, saved *filter.SavedPlugin, mix *filter.SlotMix, rate int, offline bool, clock *plugin.Transport) (plugin.Processor, error) {
	if instantiate == nil {
		return nil, errVST2Unavailable
	}

	if offline && (!approval.Offline || approval.Proxy || approval.Editor) {
		return nil, errors.New("route is not approved for headless offline processing")
	}

	if saved == nil {
		saved = &filter.SavedPlugin{Shell: approval.Shell, Version: 0x01320011, Program: -1}
		copy(saved.Type[:], "PtsV")
		binary.LittleEndian.PutUint32(saved.Unique[:], approval.ID)
	}

	if rate <= 0 {
		rate = 44100
	}

	host := &resolver{approval: approval, rate: rate, offline: offline}
	adapter := plugin.OpenVST2(host, saved, mix)
	if adapter == nil {
		return nil, errors.Join(errors.New("VST2 initialization or state restoration failed"), host.err)
	}

	return &processor{VST2: adapter, clock: clock}, nil
}
