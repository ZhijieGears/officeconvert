package cases

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/ZhijieGears/officeconvert/internal/casejson"
)

type Source struct {
	File     string
	Select   func(c map[string]any) bool
	Generate func() []map[string]any
}

// converts selects the cases of files that convert, without a password: soffice --convert-to takes none
// (LibreOffice 26.2.6's command line), so the password cases are the Gear's tests only.
func converts(c map[string]any) bool {
	p, _ := c["problems"].([]any)
	_, password := c["password"]
	return len(p) == 0 && !password
}

// ooxml selects, of those, the Office Open XML files: the catalog's function is docx, xlsx and pptx to PDF; that the
// Gear also takes the older formats is its own extra (./candidates.yaml).
func ooxml(c map[string]any) bool {
	from, _ := c["from"].(string)
	return converts(c) && (from == "docx" || from == "xlsx" || from == "pptx")
}

var Sources = map[string]Source{
	"转 OOXML": {File: "to-ooxml.json", Select: converts},
	"转 PDF":   {File: "to-pdf.json", Select: ooxml},
}

func Of(part string) (Source, error) {
	s, ok := Sources[part]
	if !ok {
		return Source{}, fmt.Errorf("no case source for part %q in bench/cases", part)
	}
	return s, nil
}

func (s Source) Read(part, root string) ([]map[string]any, []string, error) {
	var out []map[string]any
	var echo []string
	if s.File != "" {
		b, err := os.ReadFile(filepath.Join(root, "tests", "cases", s.File))
		if err != nil {
			return nil, nil, err
		}
		var f struct {
			Echo  []string         `json:"echo"`
			Cases []map[string]any `json:"cases"`
		}
		if err := casejson.Decode(b, &f); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", s.File, err)
		}
		echo = f.Echo
		for _, c := range f.Cases {
			c = casejson.ForBuild(c)
			if s.Select == nil || s.Select(c) {
				out = append(out, c)
			}
		}
	}
	if s.Generate != nil {
		out = append(out, s.Generate()...)
	}
	if len(out) == 0 {
		return nil, nil, fmt.Errorf("%s: no cases selected from the file %q and none generated", part, s.File)
	}
	return out, echo, nil
}
