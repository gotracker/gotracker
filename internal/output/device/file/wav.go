package file

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"

	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/mixing/sampling"
)

type fileWav struct {
	mix     mixing.Mixer
	sampFmt sampling.Format
	pcm24   bool

	f            *os.File
	w            *bufio.Writer
	sz           uint32
	riffOverhead uint32
}

const wavFileChunkSizePos = 4

var errWAVSizeLimit = errors.New("WAV output exceeds RIFF size limit")

func newFileWavDevice(settings deviceCommon.Settings) (File, error) {
	if err := validateFileSettings(settings); err != nil {
		return nil, err
	}

	fd := fileWav{
		mix: mixing.Mixer{
			Channels: settings.Channels,
		},
	}

	switch settings.BitsPerSample {
	case 8:
		fd.sampFmt = sampling.Format8BitUnsigned
	case 16:
		fd.sampFmt = sampling.Format16BitLESigned
	case 24:
		fd.pcm24 = true
	default:
		return nil, fmt.Errorf("unsupported WAV bit depth %d: expected 8, 16 or 24",
			settings.BitsPerSample)
	}

	blockAlign := settings.Channels * settings.BitsPerSample / 8
	if int64(settings.SamplesPerSecond) > math.MaxUint32/int64(blockAlign) {
		return nil, fmt.Errorf("WAV byte rate exceeds 32 bits at %d Hz",
			settings.SamplesPerSecond)
	}

	byteRate := uint32(settings.SamplesPerSecond) * uint32(blockAlign)
	f, err := os.OpenFile(settings.Filepath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0644)
	if err != nil {
		return nil, err
	}

	if f == nil {
		return nil, errors.New("unexpected file error")
	}

	w := bufio.NewWriter(f)
	// RIFF header
	if _, err := w.Write([]byte{'R', 'I', 'F', 'F'}); err != nil { // ChunkID
		return nil, err
	}

	if err := binary.Write(w, binary.LittleEndian, uint32(0)); err != nil { // ChunkSize
		return nil, err
	}

	if _, err := w.Write([]byte{'W', 'A', 'V', 'E'}); err != nil { // Format
		return nil, err
	}

	// fmt header
	if _, err := w.Write([]byte{'f', 'm', 't', ' '}); err != nil { // Subchunk1ID
		return nil, err
	}

	formatSize := uint32(16)
	formatTag := uint16(1)
	if settings.Channels > 4 || settings.Channels == 4 && settings.WAVFormatEx {
		formatSize, formatTag = 40, 0xfffe
	} else if settings.WAVFormatEx {
		formatSize += 2
	}

	fd.riffOverhead = 20 + formatSize
	if err := binary.Write(w, binary.LittleEndian, formatSize); err != nil { // Subchunk1Size
		return nil, err
	}

	if err := binary.Write(w, binary.LittleEndian, formatTag); err != nil {
		return nil, err
	}

	if err := binary.Write(w, binary.LittleEndian, uint16(settings.Channels)); err != nil { // NumChannels
		return nil, err
	}

	if err := binary.Write(w, binary.LittleEndian, uint32(settings.SamplesPerSecond)); err != nil { // SampleRate
		return nil, err
	}

	if err := binary.Write(w, binary.LittleEndian, byteRate); err != nil { // ByteRate
		return nil, err
	}

	if err := binary.Write(w, binary.LittleEndian, uint16(blockAlign)); err != nil { // BlockAlign
		return nil, err
	}

	if err := binary.Write(w, binary.LittleEndian, uint16(settings.BitsPerSample)); err != nil { // BitsPerSample
		return nil, err
	}

	if formatSize == 40 {
		var extension [24]byte
		binary.LittleEndian.PutUint16(extension[:], 22)
		binary.LittleEndian.PutUint16(extension[2:], uint16(settings.BitsPerSample))
		binary.LittleEndian.PutUint32(extension[4:], mixing.SpeakerMask(settings.Channels))
		copy(extension[8:], []byte{1, 0, 0, 0, 0, 0, 0x10, 0, 0x80, 0, 0, 0xaa, 0, 0x38, 0x9b, 0x71})
		if _, err := w.Write(extension[:]); err != nil {
			return nil, err
		}
	} else if settings.WAVFormatEx {
		if err := binary.Write(w, binary.LittleEndian, uint16(0)); err != nil {
			return nil, err
		}
	}

	// data header
	if _, err := w.Write([]byte{'d', 'a', 't', 'a'}); err != nil { // Subchunk2ID
		return nil, err
	}

	if err := binary.Write(w, binary.LittleEndian, uint32(0)); err != nil { // Subchunk2Size
		return nil, err
	}

	fd.f = f
	fd.w = w

	return &fd, nil
}

// Play starts the wave output device playing
func (d *fileWav) Play(in <-chan *deviceCommon.Buffer, onWrittenCallback WrittenCallback) error {
	return d.PlayWithCtx(context.Background(), in, onWrittenCallback)
}

// PlayWithCtx starts the wave output device playing
func (d *fileWav) PlayWithCtx(ctx context.Context, in <-chan *deviceCommon.Buffer, onWrittenCallback WrittenCallback) error {
	maxDataSize := uint64((math.MaxUint32 - d.riffOverhead) &^ 1)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case row, ok := <-in:
			if !ok {
				return nil
			}

			metadata := row.Row
			var pcm []byte
			if d.pcm24 {
				pcm = row.PCM24LE(d.mix.Channels)
			} else {
				pcm = row.PCM(d.mix.Channels, d.sampFmt)
			}

			if uint64(d.sz)+uint64(len(pcm)) > maxDataSize {
				row.Release()
				return errWAVSizeLimit
			}

			sz, err := d.w.Write(pcm)
			row.Release()
			if err != nil {
				return err
			}

			d.sz += uint32(sz)
			if onWrittenCallback != nil {
				onWrittenCallback(metadata)
			}
		}
	}
}

// Close closes the wave output device
func (d *fileWav) Close() error {
	padding := d.sz & 1
	var err error
	if padding != 0 {
		err = d.w.WriteByte(0)
	}

	if err == nil {
		err = d.w.Flush()
	}

	if err == nil {
		var size [4]byte
		binary.LittleEndian.PutUint32(size[:], d.riffOverhead+d.sz+padding)
		_, err = d.f.WriteAt(size[:], wavFileChunkSizePos)
		if err == nil {
			binary.LittleEndian.PutUint32(size[:], d.sz)
			_, err = d.f.WriteAt(size[:], int64(d.riffOverhead)+4)
		}
	}

	d.w = nil
	return errors.Join(err, d.f.Close())
}

func init() {
	fileDeviceMap[".wav"] = newFileWavDevice
}
