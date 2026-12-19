package compare

import (
	"fmt"
	"slices"

	"github.com/ZhijieGears/devkit/go/bench"

	"github.com/ZhijieGears/officeconvert/bench/adapt/external"
	"github.com/ZhijieGears/officeconvert/bench/adapt/own"
	"github.com/ZhijieGears/officeconvert/bench/adapt/readings"
	"github.com/ZhijieGears/officeconvert/bench/adapt/soffice"
	"github.com/ZhijieGears/officeconvert/bench/adapt/unoserver"
	"github.com/ZhijieGears/officeconvert/bench/cases"
	"github.com/ZhijieGears/officeconvert/internal/casejson"
)

const Own = "自己写"

type Candidate struct {
	Name      string
	Footprint string
	Prepare   func(c map[string]any) any
	Run       func(in any) any
	// Meter reads what the candidate's own processes use outside the Go process, when it has any.
	Meter *readings.Meter
}

func (c Candidate) Input(k map[string]any) any {
	if c.Prepare == nil {
		return k
	}
	return c.Prepare(k)
}

type Part struct {
	Name       string
	Input      []string
	Candidates []Candidate
	Check      func(got any, k map[string]any) bool
}

// check compares what a candidate's result can be compared by: converted files differ byte by byte from run to run,
// so the format made (to), the page count and the problems; the content is read back by the Gear's own tests
// (./README.md, 测试).
func check(keys ...string) func(got any, k map[string]any) bool {
	return func(got any, k map[string]any) bool {
		g, ok := got.(map[string]any)
		if !ok {
			return false
		}
		for _, key := range keys {
			if fmt.Sprint(g[key]) != fmt.Sprint(k[key]) {
				return false
			}
		}
		return true
	}
}

var Parts = []Part{
	{
		Name: "转 OOXML", Check: check("to", "problems"),
		Candidates: []Candidate{
			{Name: Own, Footprint: "own-ooxml", Prepare: own.PrepareOoxml, Run: own.RunOoxml, Meter: own.Meter},
			{Name: "unoserver", Footprint: "unoserver-ooxml", Prepare: unoserver.PrepareOoxml, Run: unoserver.RunOoxml, Meter: unoserver.Meter},
			{Name: "soffice", Footprint: "soffice-ooxml", Prepare: soffice.PrepareOoxml, Run: soffice.RunOoxml, Meter: soffice.Meter},
			{Name: "office_oxide", Prepare: external.Prepare, Run: external.RunOfficeOxide},
			{Name: "HuiTurn doc2docx/xls2xlsx/ppt2pptx", Prepare: external.Prepare, Run: external.RunHuiTurn},
			{Name: "jubarte", Prepare: external.Prepare, Run: external.RunJubarte},
		},
	},
	{
		Name: "转 PDF", Check: check("pages", "problems"),
		Candidates: []Candidate{
			{Name: Own, Footprint: "own-pdf", Prepare: own.PreparePdf, Run: own.RunPdf, Meter: own.Meter},
			{Name: "unoserver", Footprint: "unoserver-pdf", Prepare: unoserver.PreparePdf, Run: unoserver.RunPdf, Meter: unoserver.Meter},
			{Name: "soffice", Footprint: "soffice-pdf", Prepare: soffice.PreparePdf, Run: soffice.RunPdf, Meter: soffice.Meter},
		},
	},
}

func Find(names []string) ([]Part, error) {
	if len(names) == 0 {
		return Parts, nil
	}
	var out []Part
	for _, n := range names {
		i := slices.IndexFunc(Parts, func(p Part) bool { return p.Name == n })
		if i < 0 {
			return nil, fmt.Errorf("no part named %q", n)
		}
		out = append(out, Parts[i])
	}
	return out, nil
}

func (p Part) Cases(root string) ([]map[string]any, []string, error) {
	src, err := cases.Of(p.Name)
	if err != nil {
		return nil, nil, err
	}
	return src.Read(p.Name, root)
}

func (p Part) BenchCandidates(cs []map[string]any) []bench.Candidate {
	var out []bench.Candidate
	for i, c := range p.Candidates {
		if c.Footprint == "" {
			continue
		}
		b := bench.Candidate{Index: i, Calls: make([]func(), len(cs))}
		for j, k := range cs {
			in := c.Input(k)
			b.Calls[j] = func() { c.Run(in) }
		}
		out = append(out, b)
	}
	return out
}

func (p Part) Passes(c Candidate, in any, k map[string]any, echo []string) (pass bool) {
	defer func() {
		if recover() != nil {
			pass = false
		}
	}()
	if p.Check != nil {
		return p.Check(c.Run(in), k)
	}
	return casejson.Matches(c.Run(in), k, p.Input, echo)
}
