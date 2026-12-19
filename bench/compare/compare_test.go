package compare

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZhijieGears/devkit/go/bench"

	"github.com/ZhijieGears/officeconvert/bench/adapt/convsvc"
)

var root = filepath.Join("..", "..")

func TestMain(m *testing.M) {
	code := m.Run()
	convsvc.Stop()
	os.Exit(code)
}

func TestCorrectness(t *testing.T) {
	for _, p := range Parts {
		cases, echo, err := p.Cases(root)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range p.Candidates {
			passed := 0
			for _, k := range cases {
				if p.Passes(c, c.Input(k), k, echo) {
					passed++
				}
			}
			t.Logf("CASES\t%s\t%s\t%d/%d", p.Name, c.Name, passed, len(cases))
		}
	}
}

func BenchmarkParts(b *testing.B) {
	var names []string
	for _, n := range strings.Split(os.Getenv("PARTS"), "\n") {
		if n != "" {
			names = append(names, n)
		}
	}
	parts, err := Find(names)
	if err != nil {
		b.Fatal(err)
	}
	for _, p := range parts {
		cases, _, err := p.Cases(root)
		if err != nil {
			b.Fatal(err)
		}
		cands := p.BenchCandidates(cases)
		for _, c := range p.Candidates {
			if c.Meter != nil {
				c.Meter.Begin()
			}
		}
		b.Run(p.Name, func(b *testing.B) { bench.Part(b, cands) })
		// The resources the candidates' own processes used in this round, which the benchmark's readings leave out
		// (./README.md, 候选与选择).
		for _, c := range p.Candidates {
			if c.Meter != nil && c.Footprint != "" {
				fmt.Println(c.Meter.Line(p.Name, c.Name))
			}
		}
	}
}
