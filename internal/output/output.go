package output

import (
	playerFeature "github.com/gotracker/gotracker/internal/feature"
	"github.com/gotracker/gotracker/internal/output/device"
	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/playback/player/feature"
)

type devicePriority int

// the further down the list, the higher the priority
const (
	devicePriorityNone = devicePriority(iota)
	devicePriorityFile
	devicePriorityPulseAudio
	devicePriorityWinmm
	devicePriorityDirectSound
)

var (
	// DefaultOutputDeviceName is the default device name
	DefaultOutputDeviceName = "none"

	devicePriorityMap = make(map[string]devicePriority)
)

func calculateOptimalDefaultOutputDeviceName() string {
	preferredPriority := devicePriority(0)
	preferredName := "none"
	for name := range device.Map {
		if priority, ok := devicePriorityMap[name]; ok && priority > preferredPriority {
			preferredName = name
			preferredPriority = priority
		}
	}

	return preferredName
}

func DeviceFeatures(name string) (deviceCommon.Kind, []feature.Feature) {
	kind := device.Map[name].Kind
	switch kind {
	case deviceCommon.KindFile:
		return kind, []feature.Feature{
			feature.SongLoop{Count: 0},
			playerFeature.PlayerSleepInterval{Enabled: false},
		}

	case deviceCommon.KindSoundCard:
		if name == "winmm" {
			return kind, []feature.Feature{
				playerFeature.PlayerSleepInterval{Enabled: false},
			}
		}
	}

	return kind, nil
}

// Setup finalizes the output device preference system
func Setup() {
	DefaultOutputDeviceName = calculateOptimalDefaultOutputDeviceName()
}

// DeviceInfo returns information about a device
type DeviceInfo struct {
	Priority int
	Kind     deviceCommon.Kind
}

func GetOutputDevices() map[string]DeviceInfo {
	m := make(map[string]DeviceInfo)
	for k, v := range devicePriorityMap {
		if d, ok := device.Map[k]; ok {
			m[k] = DeviceInfo{
				Priority: int(v),
				Kind:     d.Kind,
			}
		}
	}
	return m
}

func init() {
	_ = devicePriorityNone // lint
	devicePriorityMap["file"] = devicePriorityFile
	devicePriorityMap["pulseaudio"] = devicePriorityPulseAudio
	devicePriorityMap["winmm"] = devicePriorityWinmm
	devicePriorityMap["directsound"] = devicePriorityDirectSound
}
