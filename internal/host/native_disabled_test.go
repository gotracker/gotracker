//go:build !windows || !amd64 || (!jack && !vst2)

package host

import (
	"strings"
	"testing"

	"github.com/gotracker/gotracker/internal/vst"
	"github.com/gotracker/playback/filter"
	"github.com/gotracker/playback/player/machine/settings"
)

func TestNativeRoutesWithoutBackends(t *testing.T) {
	fingerprint := strings.Repeat("0", 64)
	profile := Profile{
		Strict: true,
		Slots: map[uint32]string{
			1: "jack",
			2: "vst2",
		},
		Routes: map[string]Route{
			"jack": {
				Approved: true,
				Output:   "rack",
				JACK: &JACKConfig{
					Library: "missing.dll",
					SHA256:  fingerprint,
				},
			},
			"vst2": {
				Approved: true,
				Plugin: &vst.Approval{
					Path:   "missing.dll",
					SHA256: fingerprint,
					ID:     1,
				},
			},
		},
	}

	session := Session{Rate: 48000, Profile: profile}
	if err := session.Configure(&settings.UserSettings{}); err != nil {
		t.Fatal(err)
	}

	for slot, tag := range profile.Slots {
		processor, handled, err := session.OpenSlot(slot, nil, &filter.SlotMix{})
		if processor != nil || !handled || err == nil || !strings.Contains(err.Error(), "-tags "+tag) {
			t.Fatalf("slot %d: expected unavailable %s backend, got %v, %t, %v",
				slot,
				tag,
				processor,
				handled,
				err)
		}
	}
}
