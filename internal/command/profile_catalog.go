package command

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/gotracker/gotracker/internal/play"
)

type profileCatalog []play.PlaybackProfile

func (catalog profileCatalog) lookup(name string) (play.PlaybackProfile, error) {
	key := strings.ToLower(strings.TrimSpace(name))
	for _, profile := range catalog {
		if profile.Name == key || slices.Contains(profile.Aliases, key) {
			return profile, nil
		}
	}

	return play.LookupProfile(name)
}

func loadProfiles(path string) (profileCatalog, error) {
	if path == "" {
		return nil, nil
	}

	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}

	defer file.Close()
	catalog, err := decodeProfiles(file)
	if err != nil {
		return nil, fmt.Errorf("%s: %w",
			path,
			err)
	}

	return catalog, nil
}

var profileName = regexp.MustCompile(`^[a-z0-9]+([./_-][a-z0-9]+)*$`)

func decodeProfiles(reader io.Reader) (profileCatalog, error) {
	var document struct {
		Profiles map[string]*profileDefinition `yaml:"profiles"`
	}

	decoder := yaml.NewDecoder(reader)
	decoder.KnownFields(true)
	if err := decoder.Decode(&document); err != nil {
		return nil, err
	}

	if document.Profiles == nil {
		return nil, errors.New("expected a profiles mapping")
	}

	if err := decoder.Decode(new(yaml.Node)); err != io.EOF {
		return nil, errors.New("expected a single YAML document")
	}

	names := slices.Sorted(maps.Keys(document.Profiles))
	owners := make(map[string]string)
	for _, name := range names {
		if document.Profiles[name] == nil {
			return nil, fmt.Errorf("profile %q: expected a mapping", name)
		}

		for _, key := range append([]string{name}, document.Profiles[name].Aliases...) {
			if !profileName.MatchString(key) {
				return nil, fmt.Errorf("invalid profile name or alias %q",
					key)
			}

			if _, reserved := play.BuiltinProfile(key); reserved || owners[key] != "" {
				return nil, fmt.Errorf("duplicate profile name or alias %q",
					key)
			}

			owners[key] = name
		}
	}

	resolved := make(map[string]play.PlaybackProfile)
	visiting := make(map[string]bool)
	var resolve func(string) (play.PlaybackProfile, error)
	resolve = func(key string) (play.PlaybackProfile, error) {
		name := owners[strings.ToLower(strings.TrimSpace(key))]
		if name == "" {
			return play.LookupProfile(key)
		}

		if profile, ok := resolved[name]; ok {
			return profile, nil
		}

		if visiting[name] {
			return play.PlaybackProfile{}, fmt.Errorf("profile inheritance cycle at %q",
				name)
		}

		visiting[name] = true
		definition := document.Profiles[name]
		if definition.Extends == "" {
			definition.Extends = "default"
		}

		base, err := resolve(definition.Extends)
		if err != nil {
			return play.PlaybackProfile{}, fmt.Errorf("profile %q: %w",
				name,
				err)
		}

		profile, err := definition.apply(name, base)
		if err != nil {
			return play.PlaybackProfile{}, fmt.Errorf("profile %q: %w",
				name,
				err)
		}

		resolved[name] = profile
		delete(visiting, name)
		return profile, nil
	}

	var catalog profileCatalog
	for _, name := range names {
		profile, err := resolve(name)
		if err != nil {
			return nil, err
		}

		catalog = append(catalog, profile)
	}

	return catalog, nil
}
