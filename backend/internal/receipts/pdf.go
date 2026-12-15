package receipts

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The receipt PDF is written by hand: one A4 page, the standard Helvetica
// fonts (not embedded) with WinAnsiEncoding, no timestamps and no random ids,
// so the same receipt always renders to the same bytes.

// The not-EBM notice, printed on every receipt PDF.
const (
	NoticeTitle = "NOT an EBM / RRA fiscal invoice"
	NoticeLine1 = "This is a payment receipt for a prepaid wallet charging session."
	NoticeLine2 = "It is NOT an EBM / RRA fiscal invoice and cannot be used as one."
)

// SimulatedMarker is printed on receipts of simulated chargers.
const SimulatedMarker = "SIMULATED"

const (
	pageW, pageH = 595.0, 842.0
	maxValueLen  = 48 // characters of a free-text value that fit the column
)

// RenderPDF returns the receipt as a PDF document.
func RenderPDF(r Receipt) []byte {
	var cs bytes.Buffer // the page content stream

	// Accent bar: the brand green, accent only.
	cs.WriteString("0 0.655 0.204 rg 0 822 595 20 re f\n")

	text(&cs, "F2", 22, 50, 80, navy, "Enebula Charge")
	text(&cs, "F1", 12, 50, 100, navy, "Payment receipt")
	text(&cs, "F2", 12, 350, 80, navy, r.Number)

	top := 130.0
	if r.Simulated {
		cs.WriteString(navyRGB + " RG 1.5 w 50 " + num(pageH-top-34) + " 495 34 re S\n")
		text(&cs, "F2", 14, 62, top+16, navy, SimulatedMarker)
		text(&cs, "F1", 10, 150, top+15, navy, "Test charger: no real energy was delivered.")
		top += 50
	}

	kv := [][2]string{
		{"Receipt number", r.Number},
		{"Session", r.SessionID.String()},
		{"Customer", r.Customer.PhoneMasked},
		{"Station", r.Station.Name},
	}
	if strings.TrimSpace(r.Station.Address) != "" {
		kv = append(kv, [2]string{"Address", r.Station.Address})
	}
	kv = append(kv,
		[2]string{"Connector", "#" + strconv.Itoa(r.Connector.Number)},
		[2]string{"Started", formatTime(r)},
		[2]string{"Ended", formatEnd(r)},
		[2]string{"Duration", formatDuration(r.DurationS)},
		[2]string{"Energy", formatKWh(r.EnergyWh)},
	)
	// VAT lines only when the receipt carries VAT (VAT-registered issuer).
	if r.VATBps > 0 {
		kv = append(kv,
			[2]string{"Unit price (VAT included)", formatRWF(r.UnitPriceRWFKWh) + " / kWh"},
			[2]string{"Subtotal (before VAT)", formatRWF(r.SubtotalRWF)},
			[2]string{"VAT (" + formatBps(r.VATBps) + ", included)", formatRWF(r.VATRWF)},
		)
	} else {
		kv = append(kv, [2]string{"Unit price", formatRWF(r.UnitPriceRWFKWh) + " / kWh"})
	}
	if r.UnbilledRWF > 0 {
		kv = append(kv, [2]string{"Unbilled shortfall (not charged)", formatRWF(r.UnbilledRWF)})
	}
	for _, row := range kv {
		row = truncRow(row)
		rule(&cs, top+8)
		text(&cs, "F1", 10, 50, top, slate, row[0])
		text(&cs, "F1", 11, 230, top, navy, row[1])
		top += 24
	}
	rule(&cs, top+8)
	text(&cs, "F2", 12, 50, top+2, navy, "Total")
	text(&cs, "F2", 14, 230, top+2, navy, formatRWF(r.TotalRWF))
	top += 30
	for _, row := range [][2]string{
		{"Payment method", r.PaymentMethod},
		{"Payment reference", r.PaymentReference},
	} {
		row = truncRow(row)
		rule(&cs, top+8)
		text(&cs, "F1", 10, 50, top, slate, row[0])
		text(&cs, "F1", 11, 230, top, navy, row[1])
		top += 24
	}

	// The not-EBM notice, in a box.
	top += 24
	cs.WriteString(navyRGB + " RG 1 w 50 " + num(pageH-top-62) + " 495 62 re S\n")
	text(&cs, "F2", 11, 62, top+16, navy, NoticeTitle)
	text(&cs, "F1", 10, 62, top+33, navy, NoticeLine1)
	text(&cs, "F1", 10, 62, top+48, navy, NoticeLine2)

	text(&cs, "F1", 9, 50, 800, slate, "Enebula Charge - info@enebularw.com")

	return assemble(cs.Bytes(), r.Number)
}

// Colours as PDF operands: navy #0b1d3a for text and frames, slate for labels.
const (
	navyRGB = "0.043 0.114 0.227"
	navy    = navyRGB + " rg"
	slate   = "0.392 0.455 0.545 rg"
)

// text writes s at x and the distance top from the page's top edge.
func text(b *bytes.Buffer, font string, size float64, x, top float64, color, s string) {
	fmt.Fprintf(b, "BT %s /%s %s Tf %s %s Td %s Tj ET\n", color, font, num(size), num(x), num(pageH-top), pdfString(s))
}

// rule draws a thin light line across the table at top.
func rule(b *bytes.Buffer, top float64) {
	fmt.Fprintf(b, "0.796 0.835 0.882 RG 0.5 w 50 %s m 545 %s l S\n", num(pageH-top), num(pageH-top))
}

func num(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func truncRow(r [2]string) [2]string { return [2]string{r[0], clip(r[1])} }

// clip shortens s to what fits a value column, on a rune boundary.
func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ") // newlines, tabs and runs of spaces
	if utf8.RuneCountInString(s) <= maxValueLen {
		return s
	}
	r := []rune(s)
	return string(r[:maxValueLen-3]) + "..."
}

// assemble lays out the objects: catalog, pages, page, content, two fonts, info.
func assemble(content []byte, title string) []byte {
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Contents 4 0 R " +
			"/Resources << /Font << /F1 5 0 R /F2 6 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>",
		"<< /Title " + pdfString("Receipt "+title) + " /Producer (Enebula Charge) >>",
	}
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n%\xE2\xE3\xCF\xD3\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R /Info 7 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return out.Bytes()
}

// pdfString renders s as a PDF literal string in WinAnsi: every character the
// base fonts cannot show becomes '?', control characters become spaces, and
// anything outside plain ASCII or a PDF delimiter is an octal escape, so no
// input can end the string or the content stream early.
func pdfString(s string) string {
	var b strings.Builder
	b.WriteByte('(')
	for _, r := range s {
		c, ok := winAnsi(r)
		if !ok {
			c = '?'
		}
		switch {
		case c == '\\' || c == '(' || c == ')':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c < 0x20 || c > 0x7e:
			fmt.Fprintf(&b, "\\%03o", c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte(')')
	return b.String()
}

// cp1252 holds the characters Windows-1252 (WinAnsi) places in 0x80-0x9F.
var cp1252 = map[rune]byte{
	'€': 0x80, '‚': 0x82, 'ƒ': 0x83, '„': 0x84, '…': 0x85, '†': 0x86, '‡': 0x87, 'ˆ': 0x88, '‰': 0x89,
	'Š': 0x8A, '‹': 0x8B, 'Œ': 0x8C, 'Ž': 0x8E, '‘': 0x91, '’': 0x92, '“': 0x93, '”': 0x94, '•': 0x95,
	'–': 0x96, '—': 0x97, '˜': 0x98, '™': 0x99, 'š': 0x9A, '›': 0x9B, 'œ': 0x9C, 'ž': 0x9E, 'Ÿ': 0x9F,
}

// winAnsi maps r to its WinAnsi byte; control characters become a space.
func winAnsi(r rune) (byte, bool) {
	switch {
	case r < 0x20 || r == 0x7f:
		return ' ', true
	case r < 0x7f:
		return byte(r), true
	case r >= 0xA0 && r <= 0xFF:
		return byte(r), true
	}
	c, ok := cp1252[r]
	return c, ok
}

// --- formatting (integer arithmetic only) ------------------------------------

func formatRWF(n int64) string { return groupThousands(n) + " RWF" }

func groupThousands(n int64) string {
	neg := n < 0
	s := strconv.FormatInt(n, 10)
	if neg {
		s = s[1:]
	}
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// formatKWh renders Wh as kWh with 2 decimals, rounding half up.
func formatKWh(wh int64) string {
	hundredths := (wh + 5) / 10
	return fmt.Sprintf("%s.%02d kWh", groupThousands(hundredths/100), hundredths%100)
}

func formatBps(bps int) string {
	if bps%100 == 0 {
		return fmt.Sprintf("%d%%", bps/100)
	}
	return fmt.Sprintf("%d.%02d%%", bps/100, bps%100)
}

func formatDuration(s int64) string {
	return fmt.Sprintf("%dh %02dm %02ds", s/3600, s%3600/60, s%60)
}

func formatTime(r Receipt) string {
	return r.StartedAt.In(kigali).Format("02 Jan 2006, 15:04:05") + " (Kigali)"
}

func formatEnd(r Receipt) string {
	return r.EndedAt.In(kigali).Format("02 Jan 2006, 15:04:05") + " (Kigali)"
}
