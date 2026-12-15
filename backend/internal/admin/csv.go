package admin

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

// wantCSV reads ?format: "" or "json" is JSON, "csv" is CSV, anything else 400.
func wantCSV(c fiber.Ctx) (bool, error) {
	switch c.Query("format") {
	case "", "json":
		return false, nil
	case "csv":
		return true, nil
	}
	return false, invalid("format must be json or csv")
}

// csvText neutralises a text cell that a spreadsheet would run as a formula:
// one starting with = + - @ (or a tab, carriage return or line feed, which some
// spreadsheets skip before reading a formula) is prefixed with '.
func csvText(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r\n", rune(s[0])) {
		return "'" + s
	}
	return s
}

// csvCell renders one value. Numbers, times, ids and booleans are written by
// this code and cannot be formulas; every string (anything a person or a
// charger could have typed) goes through csvText.
func csvCell(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return csvText(x)
	case *string:
		if x == nil {
			return ""
		}
		return csvText(*x)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case *int:
		if x == nil {
			return ""
		}
		return strconv.Itoa(*x)
	case *int64:
		if x == nil {
			return ""
		}
		return strconv.FormatInt(*x, 10)
	case bool:
		return strconv.FormatBool(x)
	case time.Time:
		return x.UTC().Format(time.RFC3339)
	case *time.Time:
		if x == nil {
			return ""
		}
		return x.UTC().Format(time.RFC3339)
	case uuid.UUID:
		return x.String()
	case *uuid.UUID:
		if x == nil {
			return ""
		}
		return x.String()
	}
	return csvText(fmt.Sprint(v))
}

// sendCSV answers an attachment named <name>-<date>.csv. encoding/csv quotes
// cells holding commas, quotes or line breaks. truncated, when not "", says
// what is missing: it becomes the file's last row, so whoever opens the file
// sees it, and X-Truncated is true for the console.
func (s *Service) sendCSV(c fiber.Ctx, name string, header []string, rows [][]any, truncated string) error {
	if truncated != "" {
		rows = append(rows, []any{"TRUNCATED: " + truncated})
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	if err := w.Write(header); err != nil {
		return err
	}
	line := make([]string, len(header))
	for _, r := range rows {
		for i := range line {
			line[i] = ""
			if i < len(r) {
				line[i] = csvCell(r[i])
			}
		}
		if err := w.Write(line); err != nil {
			return err
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return err
	}
	noStore(c)
	c.Set("X-Truncated", strconv.FormatBool(truncated != ""))
	c.Set(fiber.HeaderContentType, "text/csv; charset=utf-8")
	c.Set(fiber.HeaderContentDisposition,
		fmt.Sprintf(`attachment; filename="%s-%s.csv"`, name, s.clock.Now().In(kigali).Format("2006-01-02")))
	return c.Status(fiber.StatusOK).Send(buf.Bytes())
}
