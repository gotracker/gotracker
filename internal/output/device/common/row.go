package common

import "github.com/gotracker/playback/player/render"

type Row struct {
	render.RowRender
	Song   int
	Orders int
}
