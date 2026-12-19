// Command fidelity scores docx to PDF converters against Word's own PDFs (./README.md, 候选与选择): a subset of the
// neurotic_docx_bench 2026-12 fixtures (https://huggingface.co/datasets/arthrod/neurotic_docx_bench-fixtures,
// ODC-By 1.0), each page rendered by the pdf Gear v0.2.0 and compared with Word's page pixel by pixel.
//
//	go run ./fidelity --dir DIR --jubarte BIN --docxide BIN --office2pdf BIN > results.json
//
// DIR holds subset.csv and files/<stem>.docx with files/<stem>.word.pdf. A document's score is 100 times the share
// of Word's page area that matches, page by page (a page one PDF lacks matches nothing); a converter that fails
// scores 0, as the bench counts it.
package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"time"

	gearkit "github.com/ZhijieGears/gearkit/go"
	"github.com/ZhijieGears/gearkit/go/datapack"
	"github.com/ZhijieGears/pdf"
	pdfgen "github.com/ZhijieGears/pdf/gen"

	"github.com/ZhijieGears/officeconvert/bench/adapt/convsvc"
	"github.com/ZhijieGears/officeconvert/bench/adapt/own"
)

// The comparison: 36 dpi and a channel threshold of 64 (of 255) look past anti-aliasing and sub-pixel glyph
// placement and see lines, breaks and missing content.
const (
	dpi       = 36
	threshold = 64
)

type doc struct {
	Stem       string             `json:"stem"`
	Pages      int                `json:"word_pages"`
	Published  string             `json:"jubarte_published_score"`
	Scores     map[string]float64 `json:"scores"`
	Failures   map[string]string  `json:"failures,omitempty"`
	MillisByID map[string]int64   `json:"ms"`
}

func main() {
	dir := flag.String("dir", "", "the subset's directory")
	bins := map[string]*string{
		"jubarte":     flag.String("jubarte", "", "jubarte 0.21.0"),
		"docxide-pdf": flag.String("docxide", "", "docxide-pdf 0.23.2"),
		"office2pdf":  flag.String("office2pdf", "", "office2pdf-cli 0.12.1"),
	}
	flag.Parse()
	defer convsvc.Stop()
	if err := run(*dir, bins); err != nil {
		fmt.Fprintln(os.Stderr, err)
		convsvc.Stop()
		os.Exit(1)
	}
}

func run(dir string, bins map[string]*string) error {
	data, err := os.MkdirTemp("", "officeconvert-fidelity-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(data) }()
	if err := datapack.Install(data, pdf.Manifest); err != nil {
		return err
	}
	pg, _, err := pdf.New(data, gearkit.Config{})
	if err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(dir, "subset.csv")) //nolint:gosec // the subset named on the command line
	if err != nil {
		return err
	}
	rows, err := csv.NewReader(f).ReadAll()
	_ = f.Close()
	if err != nil {
		return err
	}
	head := map[string]int{}
	for i, h := range rows[0] {
		head[h] = i
	}
	var docs []doc
	for _, r := range rows[1:] {
		stem := r[head["stem"]]
		in := filepath.Join(dir, "files", stem+".docx")
		word, err := os.ReadFile(filepath.Join(dir, "files", stem+".word.pdf")) //nolint:gosec // the subset's files
		if err != nil {
			return err
		}
		var pages int
		_, _ = fmt.Sscan(r[head["pages"]], &pages)
		d := doc{Stem: stem, Pages: pages, Published: r[head["jubarte_score"]], Scores: map[string]float64{}, Failures: map[string]string{}, MillisByID: map[string]int64{}}
		for name, out := range convert(in, bins) {
			d.MillisByID[name] = out.ms
			if out.err != nil {
				d.Scores[name], d.Failures[name] = 0, out.err.Error()
				continue
			}
			d.Scores[name], err = score(pg, word, out.pdf)
			if err != nil {
				d.Scores[name], d.Failures[name] = 0, err.Error()
			}
		}
		docs = append(docs, d)
		fmt.Fprintf(os.Stderr, "%s %v\n", stem[:16], d.Scores)
	}
	sum := map[string]float64{}
	for _, d := range docs {
		for k, v := range d.Scores {
			sum[k] += v
		}
	}
	mean := map[string]float64{}
	for k, v := range sum {
		mean[k] = v / float64(len(docs))
	}
	e := json.NewEncoder(os.Stdout)
	e.SetIndent("", " ")
	return e.Encode(map[string]any{
		"method": map[string]any{"renderer": "pdf Gear v0.2.0 compareLayout", "dpi": dpi, "threshold": threshold, "documents": len(docs)},
		"mean":   mean, "documents": docs,
	})
}

type output struct {
	pdf []byte
	ms  int64
	err error
}

func convert(in string, bins map[string]*string) map[string]output {
	out := map[string]output{}
	start := time.Now()
	b, err := os.ReadFile(in) //nolint:gosec // a file of the subset
	if err == nil {
		file, err := own.Pdf(b)
		out["自己写"] = output{pdf: file, err: err, ms: time.Since(start).Milliseconds()}
	}
	names := make([]string, 0, len(bins))
	for k := range bins {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		bin := *bins[name]
		if bin == "" {
			continue
		}
		dst := filepath.Join(os.TempDir(), "fidelity-"+name+".pdf")
		_ = os.Remove(dst)
		var cmd *exec.Cmd
		switch name {
		case "jubarte":
			cmd = exec.Command(bin, "convert", in, "-o", dst, "--force") //nolint:gosec // the converter named on the command line
		case "docxide-pdf":
			cmd = exec.Command(bin, in, dst) //nolint:gosec // the converter named on the command line
		default:
			cmd = exec.Command(bin, in, "-o", dst) //nolint:gosec // the converter named on the command line
		}
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		cmd = exec.CommandContext(ctx, cmd.Path, cmd.Args[1:]...) //nolint:gosec // as above
		msg, err := cmd.CombinedOutput()
		cancel()
		o := output{ms: time.Since(start).Milliseconds()}
		if err != nil {
			o.err = fmt.Errorf("%w: %.200s", err, msg)
		} else if o.pdf, err = os.ReadFile(dst); err != nil { //nolint:gosec // the converter's output
			o.err = err
		}
		out[name] = o
	}
	return out
}

func score(pg *pdf.Gear, word, got []byte) (float64, error) {
	res, err := pg.CompareLayout(context.Background(), &pdfgen.CompareRequest{
		A: pdfgen.Input{File: word}, B: pdfgen.Input{File: got},
		Dpi: pdfgen.NewOptFloat64(dpi), Threshold: pdfgen.NewOptInt(threshold),
	})
	if err != nil {
		return 0, err
	}
	if len(res.Problems) > 0 {
		return 0, fmt.Errorf("%v", res.Problems)
	}
	a, b := res.PagesA.Value, res.PagesB.Value
	n := max(a, b)
	if n == 0 {
		return 0, nil
	}
	changed := float64(n - min(a, b))
	for _, p := range res.Pages {
		if p.Page <= min(a, b) {
			changed += p.Changed
		}
	}
	return 100 * (1 - changed/float64(n)), nil
}
