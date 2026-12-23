package playlist

import (
	"fmt"
	"io"
	"math"
	"math/rand"
	"path/filepath"

	"github.com/Masterminds/semver"
	"gopkg.in/yaml.v2"

	"github.com/heucuva/optional"
)

type Playlist struct {
	songs             []Song
	currentPlayOrder  []int
	lastPlayed        []int
	lastPlayedMaxSize int
	loop              optional.Value[bool]
	randomized        optional.Value[bool]
}

func New() *Playlist {
	p := Playlist{}
	return &p
}

func (p *Playlist) Reset() {
	*p = *New()
}

type yamlPlaylist struct {
	Version string `yaml:"version,omitempty"`
	Songs   []Song `yaml:"list,omitempty"`
}

const yamlPlaylistCurrentVersion string = "1.0"

func ReadYAML(r io.Reader, basepath string) (*Playlist, error) {
	y := yaml.NewDecoder(r)

	pl := yamlPlaylist{}

	if err := y.Decode(&pl); err != nil {
		return nil, err
	}

	if pl.Version != "" {
		version, err := semver.NewVersion(pl.Version)
		if err != nil {
			return nil, fmt.Errorf("invalid playlist version %q: %w", pl.Version, err)
		}

		if version.GreaterThan(semver.MustParse(yamlPlaylistCurrentVersion)) {
			return nil, fmt.Errorf("unsupported playlist version %q (maximum supported: %s)", pl.Version, yamlPlaylistCurrentVersion)
		}
	}

	p := New()
	for _, s := range pl.Songs {
		if !filepath.IsAbs(s.Filepath) {
			s.Filepath = filepath.Join(basepath, s.Filepath)
		}

		if s.End.Order.IsSet() {
			if !s.End.Row.IsSet() {
				s.End.Row.Set(0) // assume first row of order
			}
		}
		p.Add(s)
	}

	return p, nil
}

func (p *Playlist) WriteYAML(w io.Writer) error {
	y := yaml.NewEncoder(w)
	defer y.Close()

	pl := yamlPlaylist{
		Version: yamlPlaylistCurrentVersion,
		Songs:   p.songs,
	}

	return y.Encode(&pl)
}

func (p *Playlist) Add(s Song) {
	p.songs = append(p.songs, s)
	p.currentPlayOrder = append(p.currentPlayOrder, len(p.songs)-1)
	p.lastPlayedMaxSize = int(math.Floor(float64(len(p.songs)) / (2 * math.Sqrt2)))
}

func (p *Playlist) SetLooping(value bool) {
	p.loop.Set(value)
}

func (p Playlist) IsLooping() bool {
	if v, ok := p.loop.Get(); ok {
		return v
	}
	return false
}

func (p *Playlist) SetRandomized(value bool) {
	p.randomized.Set(value)
}

func (p Playlist) IsRandomized() bool {
	if v, ok := p.randomized.Get(); ok {
		return v
	}
	return false
}

func (p *Playlist) MarkPlayed(s *Song) {
	if !p.IsRandomized() {
		// this is only useful if in randomized mode
		return
	}
	for i := range p.songs {
		if &p.songs[i] == s {
			p.lastPlayed = append(p.lastPlayed, i)
			n := len(p.lastPlayed) - p.lastPlayedMaxSize
			if n > 0 {
				p.lastPlayed = p.lastPlayed[n:]
			}
			return
		}
	}
}

func (p Playlist) GetPlaylist() []int {
	order := p.currentPlayOrder
	if !p.IsRandomized() {
		return order
	}

	shuffle := func(entries []int) {
		rand.Shuffle(len(entries), func(first, second int) {
			entries[first], entries[second] = entries[second], entries[first]
		})
	}

	shuffle(order)
	if len(p.lastPlayed) == 0 {
		return order
	}

	recent := make([]bool, len(order))
	for _, index := range p.lastPlayed {
		recent[index] = true
	}

	prefix := 0
	for position, index := range order {
		if recent[index] {
			continue
		}

		order[prefix], order[position] = order[position], order[prefix]
		prefix++
		if prefix == p.lastPlayedMaxSize {
			break
		}
	}

	shuffle(order[prefix:])
	return order
}

func (p Playlist) GetSong(idx int) *Song {
	if idx < 0 || idx >= len(p.songs) {
		return nil
	}

	return &p.songs[idx]
}
