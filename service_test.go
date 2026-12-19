package officeconvert

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	gearkit "github.com/ZhijieGears/gearkit/go"

	"github.com/ZhijieGears/officeconvert/internal/unoserver"
)

// converter is the Office-conversion base service every test converts with: two unoserver instances, as a
// deployment runs them (README.md, 基础服务), ending LibreOffice after 60 s of one conversion.
var converter *unoserver.Service

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "officeconvert-test-")
	if err == nil {
		converter, err = unoserver.Start(2, dir, 60)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "officeconvert tests:", err)
		os.Exit(1)
	}
	code := m.Run()
	converter.Stop()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// withConverter adds the test converter's addresses and the given limits to a config.
func withConverter(c gearkit.Config, limits ...string) gearkit.Config {
	raw := map[string]any{"converter": map[string]any{"addresses": converter.Addresses}}
	if len(limits) > 0 {
		l := map[string]json.RawMessage{}
		for _, kv := range limits {
			k, v, _ := strings.Cut(kv, "=")
			l[k] = json.RawMessage(v)
		}
		raw["limits"] = l
	}
	c.Raw, _ = json.Marshal(raw)
	return c
}

func TestConfigIsChecked(t *testing.T) {
	for name, raw := range map[string]string{
		"no converter":           `{}`,
		"no address":             `{"converter": {"addresses": []}}`,
		"an address without URL": `{"converter": {"addresses": ["127.0.0.1:2003"]}}`,
		"seconds 0":              `{"converter": {"addresses": ["http://127.0.0.1:2003"]}, "limits": {"seconds": 0}}`,
		"pages too many":         `{"converter": {"addresses": ["http://127.0.0.1:2003"]}, "limits": {"pages": 100001}}`,
		"file_bytes too many":    `{"converter": {"addresses": ["http://127.0.0.1:2003"]}, "limits": {"file_bytes": 104857601}}`,
	} {
		if _, _, err := New("", gearkit.Config{Raw: json.RawMessage(raw)}); err == nil {
			t.Errorf("%s: New accepts %s", name, raw)
		}
	}
	if _, _, err := New("", gearkit.Config{Raw: json.RawMessage(`{"converter": {"addresses": ["http://127.0.0.1:2003"]}}`)}); err != nil {
		t.Errorf("a valid config: %v", err)
	}
}
