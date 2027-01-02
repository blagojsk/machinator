package web

import (
	"html/template"

	"github.com/blagojsk/machinator/v2/internal/qr"
)

// drawQR draws text as an inline SVG QR code, and reports false when it cannot:
// a payload too long for the encoder, or no encoder at all. It is the seam the
// enrolment pages call; the pages show the secret and the URI as text either
// way, so a false answer costs the person a QR code and nothing else.
var drawQR = func(text string) (template.HTML, bool) {
	code, err := qr.Encode(text)
	if err != nil {
		return "", false
	}
	// The SVG is made here from numbers only; none of text reaches the markup.
	return template.HTML(code.SVG()), true
}
