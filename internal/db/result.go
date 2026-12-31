package db

import (
	"bytes"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"time"
)

type Column struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// Result holds one statement's outcome. Its rows hold exact values; the interface
// shows them through ResultView.Text.
type Result struct {
	Statement  string
	Columns    []Column
	Rows       [][]any // nil, bool, int64, float64, json.Number, json.RawMessage, string or []byte. Not nil after a search that has no columns
	Truncated  bool
	Affected   int64 // -1 if the database does not say
	DurationMS int64
	Notice     string

	database int          // the number of the one it came from, for Redis
	mongo    *mongoSource // nil if its rows cannot be found again
}

// ResultView is a result that the interface can refer to by its ID. Text gives its rows, as it would take twice the
// memory to keep the text of all of them.
type ResultView struct {
	ID string
	*Result
}

const maxCellRunes = 5000

func (r *Result) View(id string) *ResultView { return &ResultView{id, r} }

// Text returns a row as text, where nil is SQL NULL. It cuts long values, see Whole.
func (v *ResultView) Text(row int) []*string { return ViewRow(v.Rows[row]) }

// Whole returns the text of one cell without cutting it, where nil is SQL NULL.
func (v *ResultView) Whole(row, column int) *string {
	value := v.Rows[row][column]
	if value == nil {
		return nil
	}
	s := cellText(value)
	return &s
}

func ViewRow(row []any) []*string {
	cells := make([]*string, len(row))
	for j, value := range row {
		if value == nil {
			continue
		}
		s := cellText(value)
		if len(s) > maxCellRunes {
			if runes := []rune(s); len(runes) > maxCellRunes {
				s = fmt.Sprintf("%s… (%d more characters)", string(runes[:maxCellRunes]), len(runes)-maxCellRunes)
			}
		}
		cells[j] = &s
	}
	return cells
}

// Pick returns a result with only the chosen rows and columns. An empty list means all.
func (r *Result) Pick(rows, columns []int) (*Result, error) {
	out := *r
	if len(rows) > 0 {
		out.Rows = make([][]any, len(rows))
		for n, i := range rows {
			row, err := r.row(i)
			if err != nil {
				return nil, err
			}
			out.Rows[n] = row
		}
	}
	if len(columns) == 0 {
		return &out, nil
	}
	all := out.Rows
	out.Columns, out.Rows = make([]Column, len(columns)), make([][]any, len(all))
	for i := range all {
		out.Rows[i] = make([]any, len(columns))
	}
	for n, c := range columns {
		if c < 0 || c >= len(r.Columns) {
			return nil, fmt.Errorf("Column %d is not in this result.", c)
		}
		out.Columns[n] = r.Columns[c]
		for i, row := range all {
			out.Rows[i][n] = row[c]
		}
	}
	return &out, nil
}

func cellText(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case []byte:
		return "0x" + hex.EncodeToString(v)
	case json.RawMessage:
		return string(v)
	case float64:
		return floatText(v, 64)
	}
	return fmt.Sprint(v)
}

// floatText writes the shortest digits that read back as v. Large numbers get an exponent from 1e+21, as in JSON.
func floatText(v float64, bits int) string {
	if size := math.Abs(v); size >= 1 && size < 1e21 {
		return strconv.FormatFloat(v, 'f', -1, bits)
	}
	return strconv.FormatFloat(v, 'g', -1, bits)
}

// number keeps the digits the database sent, or falls back to text for
// values JSON has no number for, such as NaN.
func number(s string) any {
	if _, err := strconv.ParseFloat(s, 64); err == nil && json.Valid([]byte(s)) {
		return json.Number(s)
	}
	return s
}

func rawJSON(s string) any {
	if json.Valid([]byte(s)) {
		return json.RawMessage(s)
	}
	return s
}

// normalise maps database/sql driver values onto the types Result documents.
func normalise(v any, dbType string) any {
	switch v := v.(type) {
	case float32:
		return number(floatText(float64(v), 32))
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fmt.Sprint(v)
		}
	case time.Time:
		return v.Format("2006-01-02 15:04:05.999999999")
	case []byte:
		switch {
		case isBinaryType(dbType):
			return bytes.Clone(v)
		case dbType == "DECIMAL" || dbType == "UNSIGNED BIGINT":
			return number(string(v))
		case dbType == "JSON":
			return rawJSON(string(v))
		}
		return string(v)
	}
	return v
}

// JSON writes the rows as an array of objects, or as just the first object when single is set.
func (r *Result) JSON(single bool) (string, error) {
	keys := make([][]byte, len(r.Columns))
	used := map[string]bool{}
	for _, c := range r.Columns {
		used[c.Name] = true
	}
	seen := map[string]bool{}
	for i, c := range r.Columns {
		name := c.Name
		for n := 2; seen[name]; n++ {
			if next := fmt.Sprintf("%s_%d", c.Name, n); !used[next] {
				name = next
			}
		}
		seen[name], used[name] = true, true
		key, err := marshal(name)
		if err != nil {
			return "", err
		}
		keys[i] = key
	}
	var b bytes.Buffer
	b.WriteByte('[')
	for n, row := range r.Rows {
		if n > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('{')
		for j, value := range row {
			if j > 0 {
				b.WriteByte(',')
			}
			b.Write(keys[j])
			b.WriteByte(':')
			if raw, ok := value.([]byte); ok {
				value = cellText(raw)
			}
			cell, err := marshal(value)
			if err != nil {
				return "", err
			}
			b.Write(cell)
		}
		b.WriteByte('}')
	}
	b.WriteByte(']')
	data := b.Bytes()
	if single {
		data = data[1 : len(data)-1]
	}
	var out bytes.Buffer
	if err := json.Indent(&out, data, "", "  "); err != nil {
		return "", err
	}
	return out.String(), nil
}

func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	err := enc.Encode(v)
	return bytes.TrimSpace(b.Bytes()), err
}

func (r *Result) CSV(w io.Writer) error {
	out := csv.NewWriter(w)
	if err := out.Write(columnNames(r.Columns)); err != nil {
		return err
	}
	for _, row := range r.Rows {
		if err := writeCSVRow(w, out, row); err != nil {
			return err
		}
	}
	out.Flush()
	return out.Error()
}

func columnNames(cols []Column) []string {
	names := make([]string, len(cols))
	for i, c := range cols {
		names[i] = c.Name
	}
	return names
}

// writeCSVRow writes a row to out, which must write to w.
func writeCSVRow(w io.Writer, out *csv.Writer, row []any) error {
	record := make([]string, len(row))
	for i, v := range row {
		record[i] = cellText(v)
	}
	if len(record) == 1 && record[0] == "" {
		// csv.Writer would leave a blank line, which readers skip.
		out.Flush()
		_, err := io.WriteString(w, "\"\"\n")
		return errors.Join(out.Error(), err)
	}
	return out.Write(record)
}
