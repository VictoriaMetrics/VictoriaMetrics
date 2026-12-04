package logger

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/flagutil"
)

func TestParseMaskRuleSuccess(t *testing.T) {
	f := func(s, reExpected, replacementExpected string) {
		t.Helper()
		mr, err := parseMaskRule(s)
		if err != nil {
			t.Fatalf("unexpected error when parsing %q: %s", s, err)
		}
		if re := mr.re.String(); re != reExpected {
			t.Fatalf("unexpected regexp; got %q; want %q", re, reExpected)
		}
		if mr.replacement != replacementExpected {
			t.Fatalf("unexpected replacement; got %q; want %q", mr.replacement, replacementExpected)
		}
	}

	f(`s/foo/bar/`, `foo`, `bar`)

	// escaped slashes
	f(`s/a\/b/c\/d/`, `a\/b`, `c/d`)

	// empty replacement
	f(`s/token=\S+//`, `token=\S+`, ``)
}

func TestParseMaskRuleFailure(t *testing.T) {
	f := func(s string) {
		t.Helper()
		if _, err := parseMaskRule(s); err == nil {
			t.Fatalf("expecting non-nil error when parsing %q", s)
		}
	}

	// missing s/ prefix
	f(`foo/bar/`)

	// missing slash after the regexp
	f(`s/foo`)

	// missing trailing slash
	f(`s/foo/bar`)

	// unsupported suffix
	f(`s/foo/bar/g`)

	// an even number of backslashes doesn't escape the slash
	f(`s/a\\/b/c/`)

	// invalid regexp
	f(`s/foo(/bar/`)

	// empty regexp matches at every position
	f(`s//bar/`)
}

func TestMaskLogMessage(t *testing.T) {
	f := func(rules []string, msg, resultExpected string) {
		t.Helper()
		var mrs []maskRule
		for _, s := range rules {
			mr, err := parseMaskRule(s)
			if err != nil {
				t.Fatalf("unexpected error when parsing %q: %s", s, err)
			}
			mrs = append(mrs, mr)
		}
		result := maskLogMessage(mrs, msg)
		if result != resultExpected {
			t.Fatalf("unexpected result; got %q; want %q", result, resultExpected)
		}
	}

	// no rules
	f(nil, "user=foo token=bar", "user=foo token=bar")

	// all the matches are replaced
	f([]string{`s/token=\S+/token=***/`}, "token=a token=b", "token=*** token=***")

	// rules are applied in order
	f([]string{`s/foo/bar/`, `s/bar/baz/`}, "foo bar", "baz baz")

	// capture groups
	f([]string{`s/(user)=\S+/$1=***/`}, "user=foo", "user=***")
	f([]string{`s/(user)=\S+/${1}x=***/`}, "user=foo", "userx=***")
}

func TestMaskLogOutput(t *testing.T) {
	var bb bytes.Buffer
	SetOutputForTests(&bb)
	disableTimestampsOrig := *disableTimestamps
	loggerFormatOrig := *loggerFormat
	defer func() {
		ResetOutputForTest()
		*disableTimestamps = disableTimestampsOrig
		*loggerFormat = loggerFormatOrig
		maskRules = nil
	}()
	*disableTimestamps = true
	for _, s := range []string{`s/token=\S+/token="***"/`, `s/secret$/***/`} {
		mr, err := parseMaskRule(s)
		if err != nil {
			t.Fatalf("unexpected error when parsing %q: %s", s, err)
		}
		maskRules = append(maskRules, mr)
	}

	f := func(format string, logFunc func(), msgExpected string) {
		t.Helper()
		*loggerFormat = format
		bb.Reset()
		logFunc()
		line := bb.String()
		var msg string
		switch format {
		case "json":
			var m map[string]string
			if err := json.Unmarshal([]byte(line), &m); err != nil {
				t.Fatalf("cannot parse json log line %q: %s", line, err)
			}
			msg = m["msg"]
		default:
			fields := strings.SplitN(strings.TrimSuffix(line, "\n"), "\t", 3)
			if len(fields) != 3 {
				t.Fatalf("unexpected number of fields in log line %q", line)
			}
			msg = fields[2]
		}
		if msg != msgExpected {
			t.Fatalf("unexpected msg in log line %q; got %q; want %q", line, msg, msgExpected)
		}
	}

	for _, format := range []string{"default", "json"} {
		f(format, func() { Infof("query: %s", "token=secret123 foo") }, `query: token="***" foo`)

		// messages from the standard logger end with a newline
		f(format, func() { StdErrorLogger().Print("user secret") }, "user ***")
	}
}

func TestMaskLogOutputWithRateLimit(t *testing.T) {
	var bb bytes.Buffer
	SetOutputForTests(&bb)
	disableTimestampsOrig := *disableTimestamps
	loggerFormatOrig := *loggerFormat
	errorsPerSecondLimitOrig := *errorsPerSecondLimit
	defer func() {
		ResetOutputForTest()
		*disableTimestamps = disableTimestampsOrig
		*loggerFormat = loggerFormatOrig
		*errorsPerSecondLimit = errorsPerSecondLimitOrig
		maskRules = nil
		logLimiter.reset()
	}()
	*disableTimestamps = true
	*loggerFormat = "default"
	*errorsPerSecondLimit = 1
	mr, err := parseMaskRule(`s/^token=\S+/token=***/`)
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	maskRules = []maskRule{mr}

	// the second message from the same location gets the rate limit prefix, which mustn't prevent masking
	for range 2 {
		Errorf("token=%s", "secret")
	}
	var msgs []string
	for line := range strings.SplitSeq(strings.TrimSuffix(bb.String(), "\n"), "\n") {
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) != 3 {
			t.Fatalf("unexpected number of fields in log line %q", line)
		}
		msgs = append(msgs, fields[2])
	}
	msgsExpected := []string{"token=***", "suppressing log message with rate limit=1: token=***"}
	if !reflect.DeepEqual(msgs, msgsExpected) {
		t.Fatalf("unexpected messages; got %q; want %q", msgs, msgsExpected)
	}
}

func TestInitLoggerMask(t *testing.T) {
	defer func() {
		*loggerMask = nil
		maskRules = nil
		flagutil.UnregisterAllSecretFlags()
	}()

	// the example from the docs, the comma escaped as \x2c, empty items and the comma inside braces
	for _, s := range []string{`s/user=[^&\s]+/user=***/`, `s/token=[^&\s]+/token=***/`, `s/a\x2cb/c/,,`, `s/[0-9]{3,}/N/`} {
		if err := loggerMask.Set(s); err != nil {
			t.Fatalf("cannot set -loggerMask=%q: %s", s, err)
		}
	}
	initLoggerMask()

	if len(maskRules) != 4 {
		t.Fatalf("unexpected number of mask rules; got %d; want 4", len(maskRules))
	}
	if !flagutil.IsSecretFlag("loggermask") {
		t.Fatalf("-loggerMask must be a secret flag")
	}
	result := maskLogMessage(maskRules, "user=foo&token=bar a,b 12345")
	resultExpected := "user=***&token=*** c N"
	if result != resultExpected {
		t.Fatalf("unexpected result; got %q; want %q", result, resultExpected)
	}
}
