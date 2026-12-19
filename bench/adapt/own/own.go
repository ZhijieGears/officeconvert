// Package own calls the Gear itself, in process, over its base service, lokd (bench/adapt/convsvc; ./README.md,
// 候选与选择).
package own

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sync"

	gearkit "github.com/ZhijieGears/gearkit/go"

	"github.com/ZhijieGears/officeconvert"
	"github.com/ZhijieGears/officeconvert/bench/adapt/convsvc"
	"github.com/ZhijieGears/officeconvert/bench/adapt/readings"
	"github.com/ZhijieGears/officeconvert/gen"
)

var gear = sync.OnceValue(func() *officeconvert.Gear {
	c := gearkit.Config{}
	c.Raw, _ = json.Marshal(map[string]any{"converter": map[string]any{"addresses": []string{convsvc.Lokd().Address}}})
	g, _, err := officeconvert.New("", c)
	if err != nil {
		panic(err)
	}
	return g
})

// Meter reads lokd's cgroup.
var Meter = readings.ForCgroup(func() string { return convsvc.Lokd().Cgroup })

func source(k map[string]any) gen.Source {
	in, _ := k["input"].(string)
	b, _ := base64.StdEncoding.DecodeString(in)
	s := gen.Source{File: b}
	if p, ok := k["password"].(string); ok {
		s.Password = gen.NewOptString(p)
	}
	return s
}

func PrepareOoxml(k map[string]any) any {
	gear()
	return &gen.ConvertRequest{Files: gen.Sources{source(k)}}
}

func RunOoxml(in any) any {
	req, _ := in.(*gen.ConvertRequest)
	Meter.Calls.Add(1)
	res, err := gear().ToOoxml(context.Background(), req)
	if err != nil {
		return err
	}
	r := res.Results[0]
	return map[string]any{"to": string(r.To.Value), "problems": r.Problems, "file": []byte(r.File)}
}

func PreparePdf(k map[string]any) any {
	gear()
	return &gen.PdfRequest{Files: gen.Sources{source(k)}}
}

func RunPdf(in any) any {
	req, _ := in.(*gen.PdfRequest)
	Meter.Calls.Add(1)
	res, err := gear().ToPdf(context.Background(), req)
	if err != nil {
		return err
	}
	r := res.Results[0]
	return map[string]any{"pages": r.Pages.Value, "problems": r.Problems, "size": len(r.File)}
}

// Pdf converts one file to PDF with the Gear, for the fidelity scoring (bench/fidelity).
func Pdf(file []byte) ([]byte, error) {
	res, err := gear().ToPdf(context.Background(), &gen.PdfRequest{Files: gen.Sources{{File: file}}})
	if err != nil {
		return nil, err
	}
	if r := res.Results[0]; len(r.Problems) > 0 {
		return nil, fmt.Errorf("%v", r.Problems)
	}
	return res.Results[0].File, nil
}
