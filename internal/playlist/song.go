package playlist

import (
	"github.com/heucuva/optional"
	"gopkg.in/yaml.v2"
)

type Position struct {
	Order optional.Value[int] `yaml:"order,omitempty"`
	Row   optional.Value[int] `yaml:"row,omitempty"`
}

type Song struct {
	Filepath string              `yaml:"file,omitempty"`
	Start    Position            `yaml:"start,omitempty"`
	End      Position            `yaml:"end,omitempty"`
	Loop     Loop                `yaml:"loop,omitempty"`
	Fadeout  Fadeout             `yaml:"fadeout,omitempty"`
	Tempo    optional.Value[int] `yaml:"tempo,omitempty"`
	BPM      optional.Value[int] `yaml:"bpm,omitempty"`
}

func (s Song) MarshalYAML() (any, error) {
	var fields yaml.MapSlice
	add := func(name string, value any) {
		fields = append(fields, yaml.MapItem{Key: name, Value: value})
	}

	position := func(name string, pos Position) {
		values := make(map[string]int)
		if order, set := pos.Order.Get(); set {
			values["order"] = order
		}
		if row, set := pos.Row.Get(); set {
			values["row"] = row
		}
		if len(values) > 0 {
			add(name, values)
		}
	}

	if s.Filepath != "" {
		add("file", s.Filepath)
	}

	position("start", s.Start)
	position("end", s.End)
	if count, set := s.Loop.Count.Get(); set {
		add("loop", map[string]int{"count": count})
	}

	if length, set := s.Fadeout.Length.Get(); set {
		add("fadeout", map[string]int{"length": length})
	}

	if tempo, set := s.Tempo.Get(); set {
		add("tempo", tempo)
	}

	if bpm, set := s.BPM.Get(); set {
		add("bpm", bpm)
	}

	return fields, nil
}

type Loop struct {
	Count optional.Value[int] `yaml:"count,omitempty" default:"0"` // 0 = play 1 time / no looping; 1 = play 2 times, etc.; <0 = play indefinitely
}

func NewLoopCount(loops int) optional.Value[int] {
	return optional.NewValue(loops)
}

func NewLoopForever() optional.Value[int] {
	return NewLoopCount(-1)
}

type Fadeout struct {
	Length optional.Value[int] `yaml:"length,omitempty" default:"0"` // when Song.End (and Loop.Count) is reached, this is the number of ticks to fadeout over
}
