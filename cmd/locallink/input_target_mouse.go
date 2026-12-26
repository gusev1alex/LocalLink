package main

import (
	"encoding/binary"

	"locallink/internal/transfer"
)

// Win64 INPUT, built without calling Windows so the actual event sequence
// and signed coordinates can be checked on the client build machine.
type winInput struct {
	kind    uint32
	padding uint32
	payload [32]byte
}

func mouse(x, y int32, flags uint32, wheel int16) winInput {
	var v winInput
	binary.LittleEndian.PutUint32(v.payload[0:4], uint32(x))
	binary.LittleEndian.PutUint32(v.payload[4:8], uint32(y))
	binary.LittleEndian.PutUint32(v.payload[8:12], uint32(int32(wheel)))
	binary.LittleEndian.PutUint32(v.payload[12:16], flags)
	return v
}

func (v inputView) mouseMove(p inputPoint) winInput {
	x, y := v.absolute(p)
	return mouse(int32(x), int32(y), 0x8000|0x4000|1, 0) // ABSOLUTE | VIRTUALDESK | MOVE
}

// Button-down and wheel in relative mode omit both coordinates. An absolute
// move or full click at (0,0) still addresses the top-left pixel.
func (v inputView) mouseSequence(e transfer.Input) (seq []winInput, point inputPoint, relative bool) {
	relative = e.X == 0 && e.Y == 0 && (e.Kind == "left-down" || e.Kind == "right-down" || e.Kind == "wheel")
	seq = make([]winInput, 0, 3)
	if !relative {
		point = v.point(e.X, e.Y)
		seq = append(seq, v.mouseMove(point))
	}
	switch e.Kind {
	case "move":
	case "left-down":
		seq = append(seq, mouse(0, 0, 2, 0))
	case "right-down":
		seq = append(seq, mouse(0, 0, 8, 0))
	case "left":
		seq = append(seq, mouse(0, 0, 2, 0), mouse(0, 0, 4, 0))
	case "right":
		seq = append(seq, mouse(0, 0, 8, 0), mouse(0, 0, 16, 0))
	case "wheel":
		seq = append(seq, mouse(0, 0, 0x800, e.Wheel))
	default:
		seq = nil
	}
	return seq, point, relative
}
