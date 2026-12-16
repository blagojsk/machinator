package qr

import (
	"strconv"
	"strings"
)

// quietZone is the light border the standard asks for, in modules.
const quietZone = 4

// SVG draws the symbol, with its quiet zone, as an inline <svg> element: a
// white square and one black path, a run of dark modules to a subpath. It sets
// no width or height, so the page's CSS sizes it.
func (c *Code) SVG() string {
	side := strconv.Itoa(c.size + 2*quietZone)
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ` + side + ` ` + side +
		`" shape-rendering="crispEdges"><rect width="` + side + `" height="` + side + `" fill="#fff"/>` +
		`<path fill="#000" d="`)
	for y := range c.size {
		for x := 0; x < c.size; x++ {
			if !c.Dark(x, y) {
				continue
			}
			run := 1
			for c.Dark(x+run, y) {
				run++
			}
			b.WriteString("M" + strconv.Itoa(x+quietZone) + " " + strconv.Itoa(y+quietZone) +
				"h" + strconv.Itoa(run) + "v1h-" + strconv.Itoa(run) + "z")
			x += run
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String()
}
