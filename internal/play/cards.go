package play

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/gotracker/playback/player/machine/settings"
)

func (p *PlaybackProfile) SelectCards(spec string) error {
	var cards []settings.Platform
	for group := range strings.SplitSeq(strings.ToLower(strings.TrimSpace(spec)), "+") {
		count := 1
		if prefix, name, multiple := strings.Cut(group, "*"); multiple {
			number, err := strconv.ParseUint(prefix, 10, 8)
			if err != nil || number == 0 {
				return fmt.Errorf("invalid card count in %q", group)
			}

			count, group = int(number), name
		}

		if strings.TrimSpace(group) == "" || len(cards)+count > settings.MaxCards {
			return fmt.Errorf("invalid card rack %q: expected 1 to %d cards",
				spec,
				settings.MaxCards)
		}

		target, err := LookupTarget("platform", group, Platforms)
		if err != nil {
			return err
		}

		for range count {
			cards = append(cards, target.Value)
		}
	}

	p.SelectPlatform(cards[0])
	if len(cards) > 1 {
		p.Cards = cards
	}

	return nil
}

func (p PlaybackProfile) CardName() string {
	if len(p.Cards) == 0 {
		return PlaybackTarget[settings.Platform]{Value: p.Platform}.Name()
	}

	var groups []string
	for cards := p.Cards; len(cards) > 0; {
		count := 1
		for count < len(cards) && cards[count] == cards[0] {
			count++
		}

		name := PlaybackTarget[settings.Platform]{Value: cards[0]}.Name()
		if count > 1 {
			name = strconv.Itoa(count) + "*" + name
		}

		groups = append(groups, name)
		cards = cards[count:]
	}

	return strings.Join(groups, "+")
}
