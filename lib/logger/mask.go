package logger

import (
	"fmt"
	"log"
	"regexp"
	"strings"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/flagutil"
)

var loggerMask = flagutil.NewArrayString("loggerMask", "Optional rule in the form 's/regexp/replacement/' for masking sensitive data in log messages. "+
	"All the regexp matches are replaced. The regexp and the replacement use Go syntax. "+
	"See https://docs.victoriametrics.com/victoriametrics/single-server-victoriametrics/#masking-sensitive-data-in-logs")

func initLoggerMask() {
	// -loggerMask rules may contain parts of the masked secrets, so they mustn't be visible when exposing the flags.
	flagutil.RegisterSecretFlag("loggerMask")
	for _, s := range *loggerMask {
		if len(s) == 0 {
			continue
		}
		mr, err := parseMaskRule(s)
		if err != nil {
			log.Fatalf("cannot parse -loggerMask=%q: %s", s, err)
		}
		maskRules = append(maskRules, mr)
	}
}

var maskRules []maskRule

type maskRule struct {
	re          *regexp.Regexp
	replacement string
}

// parseMaskRule parses s in the form s/regexp/replacement/
func parseMaskRule(s string) (maskRule, error) {
	tail, ok := strings.CutPrefix(s, "s/")
	if !ok {
		return maskRule{}, fmt.Errorf("missing 's/' prefix")
	}
	n := indexUnescapedSlash(tail)
	if n < 0 {
		return maskRule{}, fmt.Errorf("missing '/' after the regexp")
	}
	expr, tail := tail[:n], tail[n+1:]
	if expr == "" {
		return maskRule{}, fmt.Errorf("regexp cannot be empty")
	}
	n = indexUnescapedSlash(tail)
	if n < 0 {
		return maskRule{}, fmt.Errorf("missing '/' after the replacement")
	}
	replacement, suffix := tail[:n], tail[n+1:]
	if suffix != "" {
		return maskRule{}, fmt.Errorf("unexpected suffix %q after the last '/'; suffixes aren't supported", suffix)
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return maskRule{}, fmt.Errorf("cannot parse regexp %q: %w", expr, err)
	}
	return maskRule{
		re:          re,
		replacement: strings.ReplaceAll(replacement, `\/`, "/"),
	}, nil
}

// indexUnescapedSlash returns the index of the first '/' in s, which isn't escaped with '\', or -1.
func indexUnescapedSlash(s string) int {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '/':
			return i
		}
	}
	return -1
}

func maskLogMessage(rules []maskRule, msg string) string {
	for _, r := range rules {
		msg = r.re.ReplaceAllString(msg, r.replacement)
	}
	return msg
}
