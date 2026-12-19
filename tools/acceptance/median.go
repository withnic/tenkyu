package main

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

const (
	RunsPerCondition = 5
	csvColumns       = 5
	// Index of the median in RunsPerCondition sorted values (the third value).
	medianIndex = RunsPerCondition / 2
)

// Condition identifies one measured condition (environment, acceptance ID, operation).
type Condition struct {
	Environment string
	ID          string
	Operation   string
}

// ConditionSummary is the sorted measurements and median of one condition.
type ConditionSummary struct {
	Condition
	Values   []float64
	MedianMS float64
}

// Measurement is one CSV row: environment, ID, operation, run number, elapsed ms.
type Measurement struct {
	Condition
	Run       int
	ElapsedMS float64
}

// ParseMeasurements reads measurement CSV rows (環境,ID,操作,回,経過 ms) with an optional header.
func ParseMeasurements(r io.Reader) ([]Measurement, error) {
	reader := csv.NewReader(r)
	reader.FieldsPerRecord = csvColumns
	reader.TrimLeadingSpace = true
	var out []Measurement
	for line := 1; ; line++ {
		rec, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if line == 1 {
			rec[0] = strings.TrimPrefix(rec[0], "\xef\xbb\xbf")
			if isHeader(rec) {
				continue
			}
		}
		m, err := parseMeasurement(rec)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		out = append(out, m)
	}
	if len(out) == 0 {
		return nil, errors.New("no measurements")
	}
	return out, nil
}

func isHeader(rec []string) bool {
	_, err := strconv.ParseFloat(strings.TrimSpace(rec[csvColumns-1]), 64)
	return err != nil
}

func parseMeasurement(rec []string) (Measurement, error) {
	for i := range rec {
		rec[i] = strings.TrimSpace(rec[i])
	}
	cond := Condition{Environment: rec[0], ID: rec[1], Operation: rec[2]}
	if cond.Environment == "" || cond.ID == "" || cond.Operation == "" {
		return Measurement{}, errors.New("empty environment, ID, or operation")
	}
	run, err := strconv.Atoi(rec[3])
	if err != nil || run < 1 || run > RunsPerCondition {
		return Measurement{}, fmt.Errorf("run must be 1..%d: %q", RunsPerCondition, rec[3])
	}
	ms, err := strconv.ParseFloat(rec[4], 64)
	if err != nil || ms < 0 {
		return Measurement{}, fmt.Errorf("invalid elapsed ms: %q", rec[4])
	}
	return Measurement{Condition: cond, Run: run, ElapsedMS: ms}, nil
}

// Summarize groups measurements by condition, requires runs 1..5 once each, and takes the sorted third value.
func Summarize(ms []Measurement) ([]ConditionSummary, error) {
	runs := map[Condition]map[int]float64{}
	var order []Condition
	for _, m := range ms {
		byRun, ok := runs[m.Condition]
		if !ok {
			byRun = map[int]float64{}
			runs[m.Condition] = byRun
			order = append(order, m.Condition)
		}
		if _, dup := byRun[m.Run]; dup {
			return nil, fmt.Errorf("%s: duplicate run %d", conditionLabel(m.Condition), m.Run)
		}
		byRun[m.Run] = m.ElapsedMS
	}
	slices.SortFunc(order, func(a, b Condition) int {
		return strings.Compare(conditionLabel(a), conditionLabel(b))
	})
	out := make([]ConditionSummary, 0, len(order))
	for _, cond := range order {
		byRun := runs[cond]
		if len(byRun) != RunsPerCondition {
			return nil, fmt.Errorf("%s: %d runs, want %d", conditionLabel(cond), len(byRun), RunsPerCondition)
		}
		values := make([]float64, 0, RunsPerCondition)
		for _, v := range byRun {
			values = append(values, v)
		}
		slices.Sort(values)
		out = append(out, ConditionSummary{Condition: cond, Values: values, MedianMS: values[medianIndex]})
	}
	return out, nil
}

func conditionLabel(c Condition) string {
	return c.Environment + "/" + c.ID + "/" + c.Operation
}

// WriteSummary prints one CSV row per condition with its median and sorted values.
func WriteSummary(w io.Writer, summaries []ConditionSummary) error {
	cw := csv.NewWriter(w)
	if err := cw.Write([]string{"環境", "ID", "操作", "件数", "中央値 ms", "測定値 ms（昇順）"}); err != nil {
		return err
	}
	for _, s := range summaries {
		vals := make([]string, len(s.Values))
		for i, v := range s.Values {
			vals[i] = formatMS(v)
		}
		row := []string{s.Environment, s.ID, s.Operation, strconv.Itoa(len(s.Values)), formatMS(s.MedianMS), strings.Join(vals, " ")}
		if err := cw.Write(row); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

func formatMS(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}
