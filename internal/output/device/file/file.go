package file

import (
	"context"

	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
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
