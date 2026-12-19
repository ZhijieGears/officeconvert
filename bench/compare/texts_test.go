package compare

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"

	gearkit "github.com/ZhijieGears/gearkit/go"
	"github.com/ZhijieGears/office"
	officegen "github.com/ZhijieGears/office/gen"
)

// squeeze drops white space and control characters, which readers differ on (./README.md, 测试).
func squeeze(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// TestCandidateTexts reads every 转 OOXML candidate's files back with the office Gear v0.2.2 and counts the input's
// texts it finds, as Apache POI 6.0.1 read them (tests/sources/poi.json): what a converter loses that the format
// check of Correctness does not see. It logs TEXTS lines and fails nothing.
func TestCandidateTexts(t *testing.T) {
	var poi struct {
		Entries []struct {
			File     string   `json:"file"`
			Password string   `json:"password"`
			Texts    []string `json:"texts"`
		} `json:"entries"`
	}
	b, err := os.ReadFile(filepath.Join(root, "tests", "sources", "poi.json"))
	if err == nil {
		err = json.Unmarshal(b, &poi)
	}
	if err != nil {
		t.Fatal(err)
	}
	reader, _, err := office.New("", gearkit.Config{})
	if err != nil {
		t.Fatal(err)
	}
	part, _ := Find([]string{"转 OOXML"})
	for _, c := range part[0].Candidates {
		found, total, whole, docs := 0, 0, 0, 0
		for _, e := range poi.Entries {
			if e.Password != "" {
				continue
			}
			data, err := os.ReadFile(filepath.Join(root, "tests", "files", e.File))
			if err != nil {
				t.Fatal(err)
			}
			res, _ := c.Run(c.Input(map[string]any{"input": base64.StdEncoding.EncodeToString(data)})).(map[string]any)
			file, _ := res["file"].([]byte)
			to, _ := res["to"].(string)
			docs++
			total += len(e.Texts)
			if file == nil {
				continue
			}
			text := readBack(t, reader, to, file)
			n := 0
			for _, s := range e.Texts {
				if strings.Contains(text, squeeze(s)) {
					n++
				}
			}
			found += n
			if n == len(e.Texts) {
				whole++
			}
		}
		t.Logf("TEXTS\t%s\t%s\ttexts %d/%d\tdocuments whole %d/%d", part[0].Name, c.Name, found, total, whole, docs)
	}
}

func readBack(t *testing.T, g *office.Gear, to string, file []byte) string {
	t.Helper()
	files := officegen.Files{officegen.File(base64.StdEncoding.EncodeToString(file))}
	var res any
	var err error
	switch to {
	case "xlsx":
		res, err = g.ReadXlsx(context.Background(), &officegen.ReadXlsxRequest{Files: files})
	case "pptx":
		res, err = g.ReadPptx(context.Background(), &officegen.ReadPptxRequest{Files: files})
	default:
		res, err = g.ReadDocx(context.Background(), &officegen.ReadDocxRequest{Files: files})
	}
	if err != nil {
		return ""
	}
	j, _ := json.Marshal(res)
	var x any
	_ = json.Unmarshal(j, &x)
	var out strings.Builder
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			out.WriteString(squeeze(v))
		case []any:
			for _, e := range v {
				walk(e)
			}
		case map[string]any:
			for _, e := range v {
				walk(e)
			}
		}
	}
	walk(x)
	return out.String()
}
