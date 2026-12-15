package receipts_test

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/receipts"
)

func sample() receipts.Receipt {
	r := receipts.Receipt{
		ID: uuid.MustParse("0198a1b2-0000-7000-8000-000000000001"), Number: "ENB-2026-000042",
		SessionID: uuid.MustParse("0198a1b2-0000-7000-8000-000000000002"),
		StartedAt: time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC), EndedAt: time.Date(2026, 12, 15, 9, 3, 7, 0, time.UTC),
		DurationS: 3787, EnergyWh: 1234, UnitPriceRWFKWh: 350, SubtotalRWF: 366, VATRWF: 66, VATBps: 1800,
		TotalRWF: 432, PaymentReference: "WLT-77", PaymentMethod: "Prepaid wallet", FiscalStatus: "not_ebm",
	}
	r.Customer.PhoneMasked = "+25078*****56"
	r.Station.Name = "Dove Hotel Kigali"
	r.Station.Address = "KG 7 Ave"
	r.Connector.Number = 1
	return r
}

// checkStructure parses the xref table and the stream length: whatever the
// receipt held, the file must stay a well-formed one-page PDF.
func checkStructure(t *testing.T, pdf []byte) {
	t.Helper()
	require.True(t, bytes.HasPrefix(pdf, []byte("%PDF-")))
	require.True(t, bytes.HasSuffix(pdf, []byte("%%EOF\n")))
	m := regexp.MustCompile(`startxref\n(\d+)\n%%EOF\n$`).FindSubmatch(pdf)
	require.NotNil(t, m)
	xref, _ := strconv.Atoi(string(m[1]))
	require.Equal(t, "xref\n", string(pdf[xref:xref+5]))
	lines := strings.Split(string(pdf[xref:]), "\n")
	require.Equal(t, "0 8", lines[1])
	for i := 1; i <= 7; i++ {
		off, err := strconv.Atoi(lines[2+i][:10])
		require.NoError(t, err)
		assert.True(t, strings.HasPrefix(string(pdf[off:]), fmt.Sprintf("%d 0 obj\n", i)), "object %d offset", i)
	}
	ls := regexp.MustCompile(`/Length (\d+) >>\nstream\n`).FindSubmatchIndex(pdf)
	require.NotNil(t, ls)
	n, _ := strconv.Atoi(string(pdf[ls[2]:ls[3]]))
	start := ls[1]
	assert.Equal(t, "endstream", string(pdf[start+n:start+n+9]), "the stream is exactly /Length bytes")
	assert.Equal(t, 1, bytes.Count(pdf, []byte("endstream")))
	assert.Equal(t, 1, bytes.Count(pdf, []byte("/Type /Page ")), "one page")
}

func TestReceiptPDF_StartsWithPDFHeader(t *testing.T) {
	pdf := receipts.RenderPDF(sample())
	checkStructure(t, pdf)
	s := string(pdf)
	assert.Contains(t, s, "/MediaBox [0 0 595 842]", "A4")
	assert.Contains(t, s, "/BaseFont /Helvetica ")
	assert.NotContains(t, s, "/FontFile", "base fonts only, nothing embedded")
	for _, want := range []string{"(ENB-2026-000042)", "(432 RWF)", "(366 RWF)", "(66 RWF)", "(VAT \\(18%, included\\))",
		"(1.23 kWh)", "(350 RWF / kWh)", "(1h 03m 07s)", "(WLT-77)", "(Prepaid wallet)", "(+25078*****56)", "(Dove Hotel Kigali)",
		"(Enebula Charge)", "(15 Dec 2026, 10:00:00 \\(Kigali\\))"} {
		assert.Contains(t, s, want)
	}
	assert.Contains(t, s, "(NOT an EBM / RRA fiscal invoice)")
	assert.Contains(t, s, "(It is NOT an EBM / RRA fiscal invoice and cannot be used as one.)")
	assert.Contains(t, s, "0 0.655 0.204 rg", "brand green accent")
	assert.Contains(t, s, "0.043 0.114 0.227 rg", "navy text")
	assert.NotContains(t, s, "SIMULATED")
	assert.NotContains(t, s, "rg RG", "colour operators carry their operands")
}

func TestReceiptPDF_Deterministic(t *testing.T) {
	assert.Equal(t, receipts.RenderPDF(sample()), receipts.RenderPDF(sample()))
	other := sample()
	other.TotalRWF = 433
	assert.NotEqual(t, receipts.RenderPDF(sample()), receipts.RenderPDF(other))
}

func TestReceiptPDF_SimulatedMarker(t *testing.T) {
	r := sample()
	r.Simulated = true
	pdf := receipts.RenderPDF(r)
	checkStructure(t, pdf)
	assert.Contains(t, string(pdf), "(SIMULATED)")
}

func TestReceiptPDF_ThousandsSeparators(t *testing.T) {
	r := sample()
	r.TotalRWF, r.SubtotalRWF, r.VATRWF = 1234567, 1046243, 188324
	r.EnergyWh = 123456
	s := string(receipts.RenderPDF(r))
	assert.Contains(t, s, "(1,234,567 RWF)")
	assert.Contains(t, s, "(123.46 kWh)")
}

// TestReceiptPDF_HostileTextCannotBreakTheFile: a station name that is huge,
// has line breaks, parentheses, backslashes, text that tries to close the
// string and the content stream, or characters the base fonts lack.
func TestReceiptPDF_HostileTextCannotBreakTheFile(t *testing.T) {
	for name, text := range map[string]string{
		"very long":     strings.Repeat("W", 5000),
		"newlines":      "Line one\nLine two\r\nLine three\t\x00\x1b\x7f",
		"delimiters":    `Back\slash (open) ) close ( \) \\ %comment <</Type /Catalog>> [ ] /Name`,
		"injection":     ") Tj ET 0 0 0 rg 0 0 595 842 re f BT (pwned) endstream endobj 8 0 obj << >> stream",
		"non-WinAnsi":   "Kigali 日本語 \U0001F697 Ωmega Ж ‮",
		"winansi":       "Café Hôtel Muhanga - été ’quote’ €5 – Ÿ",
		"empty":         "",
		"only spaces":   "   \n\n  ",
		"long accented": strings.Repeat("é", 400),
	} {
		t.Run(name, func(t *testing.T) {
			r := sample()
			r.Station.Name, r.Station.Address, r.Customer.PhoneMasked, r.PaymentReference = text, text, text, text
			r.Simulated = true
			pdf := receipts.RenderPDF(r)
			checkStructure(t, pdf)
			s := string(pdf)
			assert.Equal(t, 1, strings.Count(s, "re f\n"), "only the accent bar is filled: no injected drawing")
			assert.NotContains(t, s, "(pwned)")
			assert.Equal(t, len(regexp.MustCompile(`(?m)^BT `).FindAllString(s, -1)), len(regexp.MustCompile(`(?m) ET$`).FindAllString(s, -1)),
				"text objects balance, one per line")
			assert.NotContains(t, s, "\x00")
		})
	}
	r := sample()
	r.Station.Name = "Café (été) \\ 日本"
	s := string(receipts.RenderPDF(r))
	assert.Contains(t, s, `(Caf\351 \(\351t\351\) \\ ??)`, "accents are WinAnsi octal, the rest becomes '?'")
}
