package cli

import (
	"math"
	"testing"
)

func TestProjectFramePoint(t *testing.T) {
	// A perspective transform maps the center toward the narrower edge.
	quad := [8]float64{0, 0, 4, 0, 3, 2, 1, 2}
	x, y, ok := projectFramePoint(quad, .5, .5)
	if !ok || math.Abs(x-2) > 1e-9 || math.Abs(y-4.0/3) > 1e-9 {
		t.Fatalf("center = (%g, %g, %v)", x, y, ok)
	}
	for _, invalid := range [][8]float64{
		{},
		{0, 0, 4, 0, 0, 2, 4, 2},
		{0, 0, math.Inf(1), 0, 3, 2, 1, 2},
	} {
		if _, _, ok := projectFramePoint(invalid, .5, .5); ok {
			t.Fatalf("accepted invalid quad %v", invalid)
		}
	}
	if _, _, ok := projectFramePoint(quad, 1, .5); ok {
		t.Fatal("accepted a point outside the frame viewport")
	}
}
