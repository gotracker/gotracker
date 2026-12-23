package file

import (
	"context"
	"fmt"

	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/playback/mixing"
)

var (
	fileDeviceMap = make(map[string]FileFactory)
)

type FileFactory func(settings deviceCommon.Settings) (File, error)

type WrittenCallback func(deviceCommon.Row)

type File interface {
	Play(in <-chan *deviceCommon.Buffer, onWrittenCallback WrittenCallback) error
	PlayWithCtx(ctx context.Context, in <-chan *deviceCommon.Buffer, onWrittenCallback WrittenCallback) error
	Close() error
}

func GetFileDevice(extension string) (FileFactory, bool) {
	factory, ok := fileDeviceMap[extension]
	return factory, ok
}

func validateFileSettings(settings deviceCommon.Settings) error {
	if mixing.SpeakerMask(settings.Channels) == 0 {
		return fmt.Errorf("unsupported channel count %d: expected 1, 2, 4, 6 or 8",
			settings.Channels)
	}

	if settings.SamplesPerSecond <= 0 {
		return fmt.Errorf("invalid sample rate %d",
			settings.SamplesPerSecond)
	}

	return nil
}
