package profile

import (
	"bytes"
	"fmt"
	"strings"
)

// A very small PDF writer for the tuning report (#128): A4 pages, Helvetica
// text, lines, filled squares. No dependency; every chart in the report is
// made of these.

const (
	pdfW, pdfH = 595.0, 842.0 // A4 in points
)

// RGB is a colour, each 0..1.
type RGB struct{ R, G, B float64 }

// pdfPage collects one page's drawing commands; y counts up from the bottom.
type pdfPage struct{ buf bytes.Buffer }

// pdfDoc is a document of pages.
type pdfDoc struct{ pages []*pdfPage }

// Page starts a new page.
func (d *pdfDoc) Page() *pdfPage {
	p := &pdfPage{}
	d.pages = append(d.pages, p)
	return p
}

func pdfEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '(' || r == ')' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 32 || r > 126:
			b.WriteByte('?') // standard font, plain ASCII only
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Text writes s at (x, y) in points, size pt, bold or not.
func (p *pdfPage) Text(x, y, size float64, bold bool, c RGB, s string) {
	font := "F1"
	if bold {
		font = "F2"
	}
	fmt.Fprintf(&p.buf, "BT /%s %.1f Tf %.3f %.3f %.3f rg %.1f %.1f Td (%s) Tj ET\n", font, size, c.R, c.G, c.B, x, y, pdfEscape(s))
}

// Line draws a line of width w.
func (p *pdfPage) Line(x1, y1, x2, y2, w float64, c RGB) {
	fmt.Fprintf(&p.buf, "%.3f %.3f %.3f RG %.2f w %.1f %.1f m %.1f %.1f l S\n", c.R, c.G, c.B, w, x1, y1, x2, y2)
}

// Polyline draws connected segments through the points (x0, y0, x1, y1, ...).
func (p *pdfPage) Polyline(pts []float64, w float64, c RGB) {
	if len(pts) < 4 {
		return
	}
	fmt.Fprintf(&p.buf, "%.3f %.3f %.3f RG %.2f w %.1f %.1f m ", c.R, c.G, c.B, w, pts[0], pts[1])
	for i := 2; i+1 < len(pts); i += 2 {
		fmt.Fprintf(&p.buf, "%.1f %.1f l ", pts[i], pts[i+1])
	}
	p.buf.WriteString("S\n")
}

// Square fills a square of side s centred on (x, y).
func (p *pdfPage) Square(x, y, s float64, c RGB) {
	fmt.Fprintf(&p.buf, "%.3f %.3f %.3f rg %.1f %.1f %.1f %.1f re f\n", c.R, c.G, c.B, x-s/2, y-s/2, s, s)
}

// Bytes is the finished file.
func (d *pdfDoc) Bytes() []byte {
	var out bytes.Buffer
	var offsets []int
	obj := func(body string) {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}
	out.WriteString("%PDF-1.4\n")
	// 1 catalog, 2 pages, 3 and 4 fonts, then (page, content) pairs.
	n := len(d.pages)
	kids := make([]string, n)
	for i := range kids {
		kids[i] = fmt.Sprintf("%d 0 R", 5+2*i)
	}
	obj("<< /Type /Catalog /Pages 2 0 R >>")
	obj(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n))
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	obj("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold >>")
	for i, p := range d.pages {
		obj(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.0f %.0f] /Resources << /Font << /F1 3 0 R /F2 4 0 R >> >> /Contents %d 0 R >>",
			pdfW, pdfH, 6+2*i))
		obj(fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", p.buf.Len(), p.buf.String()))
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(offsets)+1)
	for _, o := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets)+1, xref)
	return out.Bytes()
}
