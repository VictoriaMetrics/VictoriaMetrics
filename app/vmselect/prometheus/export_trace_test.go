package prometheus

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestExportTrace(t *testing.T) {
	f := func(args string, phases ...string) {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r := httptest.NewRequest("GET", "/api/v1/export?format=private_format&"+args, nil).WithContext(ctx)
		r.Header.Set("X-Test", "private_header")
		w := httptest.NewRecorder()
		var out bytes.Buffer
		if err := handleExport(time.Now(), w, r, &out); err == nil || w.Body.Len() != 0 {
			t.Fatalf("expected export failure with empty response; got err=%v, body=%q", err, w.Body)
		}
		if len(phases) == 0 {
			if out.Len() != 0 {
				t.Fatalf("unexpected trace: %s", out.String())
			}
			return
		}
		line := out.String()
		if strings.Count(line, "\n") != 1 || !strings.HasSuffix(line, "\n") || strings.Contains(line, "private_") {
			t.Fatalf("unexpected trace output: %q", line)
		}
		var trace struct {
			Message  string
			Children []struct{ Message string }
		}
		if err := json.Unmarshal(out.Bytes(), &trace); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(trace.Message, "/api/v1/export") || len(trace.Children) != len(phases) {
			t.Fatalf("unexpected trace: %s", line)
		}
		for i, want := range phases {
			if trace.Children[i].Message != want {
				t.Fatalf("want phase %q in %s", want, line)
			}
		}
	}
	f("match[]=private_metric")
	f("trace=0&match[]=private_metric")
	f("trace=1&match[]=private_metric%7B", "parse export parameters")
	f("trace=1&match[]=private_metric", "parse export parameters", "query and export series")
	f("trace=1&reduce_mem_usage=1&match[]=private_metric", "parse export parameters", "query and export series")
	deny := flag.Lookup("denyQueryTracing")
	old := deny.Value.String()
	defer deny.Value.Set(old)
	if err := deny.Value.Set("true"); err != nil {
		t.Fatal(err)
	}
	f("trace=1&match[]=private_metric")
}
