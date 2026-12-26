// Static bridge for the macOS window. Only display data crosses this boundary.
package main

import "C"
import (
	"encoding/json"
	"locallink/internal/canvas"
	"unsafe"
)

//export LLRender
func LLRender(data *C.char, n, width C.int, pixels, metadata *C.char) C.int {
	if n < 1 || n > 1048576 || width < 320 || width > 2560 || pixels == nil || metadata == nil || data == nil {
		return 0
	}
	var s canvas.State
	if json.Unmarshal(C.GoBytes(unsafe.Pointer(data), n), &s) != nil {
		return 0
	}
	img, h := canvas.Render(s, int(width))
	b, err := json.Marshal(h)
	if err != nil || len(b) > 65536 {
		return 0
	}
	copy(unsafe.Slice((*byte)(unsafe.Pointer(pixels)), len(img.Pix)), img.Pix)
	copy(unsafe.Slice((*byte)(unsafe.Pointer(metadata)), len(b)), b)
	return C.int(len(b))
}
func main() {}
