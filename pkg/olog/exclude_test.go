package olog

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"gotest.tools/v3/assert"
)

type lazyValue struct{ v string }

func (l lazyValue) LogValue() slog.Value { return slog.StringValue(l.v) }

type lazyGroup struct{ route string }

func (l lazyGroup) LogValue() slog.Value { return slog.GroupValue(slog.String("route", l.route)) }

type countingValue struct{ n *int }

func (c countingValue) LogValue() slog.Value {
	*c.n++
	return slog.StringValue("true")
}

// nopHandler is an always-enabled handler that discards records, so
// benchmarks reach Handle (slog.DiscardHandler is never enabled).
type nopHandler struct{}

func (nopHandler) Enabled(context.Context, slog.Level) bool  { return true }
func (nopHandler) Handle(context.Context, slog.Record) error { return nil }
func (h nopHandler) WithAttrs([]slog.Attr) slog.Handler      { return h }
func (h nopHandler) WithGroup(string) slog.Handler           { return h }

func loadExcludes(t *testing.T, yaml string) error {
	t.Helper()
	p := filepath.Join(t.TempDir(), "olog.yaml")
	assert.NilError(t, os.WriteFile(p, []byte(yaml), 0o644))
	t.Cleanup(func() { excludeRules.Store(nil) })
	return ConfigureFromFile(p)
}

func newExcludeTestLogger(t *testing.T, pkg string) (*slog.Logger, *testLogCapturer) {
	t.Helper()
	tc := NewTestCapturer(t)
	SetDefaultHandler(JSONHandler)
	SetGlobalLevel(slog.LevelDebug)
	return NewWithHandler(createHandler(globalLevelRegistry, &metadata{ModulePath: "mod", PackagePath: pkg})), tc
}

func TestExclude_Message(t *testing.T) {
	assert.NilError(t, loadExcludes(t, "exclude:\n  - message: '^health ?check'\n"))
	l, tc := newExcludeTestLogger(t, "pkg")

	l.Info("healthcheck ok")
	l.Error("health check failed") // dropped at any level
	l.Info("real work")

	logs := tc.GetLogs()
	assert.Equal(t, len(logs), 1)
	assert.Equal(t, logs[0].Message, "real work")
}

func TestExclude_Attrs(t *testing.T) {
	assert.NilError(t, loadExcludes(t, `exclude:
  - attrs:
      http.route: '^/healthz$'
      probe: 'true'
`))
	l, tc := newExcludeTestLogger(t, "pkg")

	// Record attrs, grouped key, LogValuer.
	l.Info("a", slog.Group("http", slog.String("route", "/healthz")), slog.String("probe", "true"))
	l.Info("b", slog.Group("http", slog.String("route", "/healthz")), slog.Any("probe", lazyValue{"true"}))
	// Only one attr matches: kept.
	l.Info("c", slog.Group("http", slog.String("route", "/healthz")))
	l.Info("d", slog.Group("http", slog.String("route", "/other")), slog.String("probe", "true"))
	// Bound via WithAttrs and WithGroup.
	l.With("probe", "true").WithGroup("http").Info("e", "route", "/healthz")
	l.WithGroup("http").With("route", "/healthz").With(slog.String("probe", "true")).Info("f")

	logs := tc.GetLogs()
	msgs := make([]string, 0, len(logs))
	for _, e := range logs {
		msgs = append(msgs, e.Message)
	}
	// "e": probe bound before the group => "probe", route in group => "http.route": dropped.
	// "f": probe bound inside group => "http.probe": does not match "probe", kept.
	assert.DeepEqual(t, msgs, []string{"c", "d", "f"})
}

func TestExclude_BoundInlineGroupLogValuer(t *testing.T) {
	assert.NilError(t, loadExcludes(t, "exclude:\n  - attrs:\n      http.route: '^/healthz$'\n"))
	l, tc := newExcludeTestLogger(t, "pkg")

	l.WithGroup("http").With(slog.Any("", lazyGroup{"/healthz"})).Info("dropped")
	l.WithGroup("http").With(slog.Any("", lazyGroup{"/other"})).Info("kept")

	logs := tc.GetLogs()
	assert.Equal(t, len(logs), 1)
	assert.Equal(t, logs[0].Message, "kept")
}

func TestExclude_BoundLogValuerResolvedOnce(t *testing.T) {
	assert.NilError(t, loadExcludes(t, "exclude:\n  - attrs:\n      probe: 'true'\n"))
	l, tc := newExcludeTestLogger(t, "pkg")

	var n int
	bl := l.With(slog.Any("probe", countingValue{&n}))
	for range 3 {
		bl.Info("x")
	}
	assert.Equal(t, len(tc.GetLogs()), 0)
	assert.Equal(t, n, 2) // once by the sink, once by the exclude handler
}

func TestExclude_MalformedRuleSkipped(t *testing.T) {
	err := loadExcludes(t, `log:
  - address: malformedExcludeModule
    level: ERROR
exclude:
  - attrs: [route]
  - message: spam
`)
	assert.Assert(t, errors.Is(err, ErrInvalidExclude))

	got := globalLevelRegistry.Get("malformedExcludeModule")
	assert.Assert(t, got != nil, "levels should still be applied")
	assert.Equal(t, *got, slog.LevelError)

	l, tc := newExcludeTestLogger(t, "pkg")
	l.Info("spam")
	l.Info("ok")
	assert.Equal(t, len(tc.GetLogs()), 1)
}

func TestExclude_NotAList(t *testing.T) {
	err := loadExcludes(t, "exclude:\n  message: spam\n")
	assert.Assert(t, errors.Is(err, ErrInvalidExclude))
}

func TestExclude_AddressScope(t *testing.T) {
	assert.NilError(t, loadExcludes(t, "exclude:\n  - address: noisy/pkg\n    message: spam\n"))

	l, tc := newExcludeTestLogger(t, "noisy/pkg")
	l.Info("spam")
	assert.Equal(t, len(tc.GetLogs()), 0)

	l, tc = newExcludeTestLogger(t, "other/pkg")
	l.Info("spam")
	assert.Equal(t, len(tc.GetLogs()), 1)
}

func TestExclude_InvalidRulesReportedValidApplied(t *testing.T) {
	err := loadExcludes(t, `exclude:
  - message: '('
  - address: x
  - message: spam
`)
	assert.Assert(t, errors.Is(err, ErrInvalidExclude))
	l, tc := newExcludeTestLogger(t, "pkg")
	l.Info("spam")
	l.Info("ok")
	assert.Equal(t, len(tc.GetLogs()), 1)
}

func TestExclude_ReloadReplacesRules(t *testing.T) {
	p := filepath.Join(t.TempDir(), "olog.yaml")
	t.Cleanup(func() { excludeRules.Store(nil) })
	l, tc := newExcludeTestLogger(t, "pkg")

	assert.NilError(t, os.WriteFile(p, []byte("exclude:\n  - message: spam\n"), 0o644))
	assert.NilError(t, ConfigureFromFile(p))
	l.Info("spam")
	assert.Equal(t, len(tc.GetLogs()), 0)

	assert.NilError(t, os.WriteFile(p, []byte("log: []\n"), 0o644))
	assert.NilError(t, ConfigureFromFile(p))
	l.Info("spam")
	assert.Equal(t, len(tc.GetLogs()), 1)
}

func BenchmarkExclude(b *testing.B) {
	SetDefaultHandler(JSONHandler)
	for name, rules := range map[string][]ExcludeConfig{
		"NoRules":     nil,
		"MessageRule": {{Message: "^health"}},
		"AttrRule":    {{Attrs: map[string]string{"http.route": "^/healthz$"}}},
	} {
		b.Run(name, func(b *testing.B) {
			cr := make([]compiledRule, 0, len(rules))
			for i := range rules {
				r, err := compileExclude(&rules[i])
				assert.NilError(b, err)
				cr = append(cr, r)
			}
			excludeRules.Store(&cr)
			defer excludeRules.Store(nil)
			h := newExcludeHandler(nopHandler{}, []string{"pkg"})
			l := slog.New(h)
			b.ReportAllocs()
			for b.Loop() {
				l.Info("work", slog.Group("http", slog.String("route", "/x")))
			}
		})
	}
}

func BenchmarkExcludeWith(b *testing.B) {
	h := newExcludeHandler(nopHandler{}, []string{"pkg"})
	l := slog.New(h).WithGroup("req")
	b.ReportAllocs()
	for b.Loop() {
		l.With("org", "o1", "user", 42).Info("work")
	}
}

func TestExclude_UnknownKeyRejected(t *testing.T) {
	err := loadExcludes(t, `exclude:
  - adress: other/pkg
    message: spam
  - message: noise
`)
	assert.Assert(t, errors.Is(err, ErrInvalidExclude))
	assert.ErrorContains(t, err, `unknown key "adress"`)

	l, tc := newExcludeTestLogger(t, "pkg")
	l.Info("spam") // the typo'd rule must not apply to every logger
	l.Info("noise")
	assert.Equal(t, len(tc.GetLogs()), 1)
}

func TestExclude_Level(t *testing.T) {
	// Case-insensitive, and combined with message, attrs and address.
	assert.NilError(t, loadExcludes(t, `exclude:
  - message: '^/api\.Mint/MintToken$'
    level: info
  - attrs:
      probe: 'true'
    level: WARN
  - address: noisy/pkg
    message: chatty
    level: DEBUG
`))
	l, tc := newExcludeTestLogger(t, "pkg")

	l.Info("/api.Mint/MintToken")  // dropped: message and level match
	l.Error("/api.Mint/MintToken") // kept: same message, other level
	l.Warn("/api.Mint/MintToken")  // kept: same message, other level
	l.Warn("w", "probe", "true")   // dropped: attrs and level match
	l.Info("i", "probe", "true")   // kept: attrs match, level does not
	l.Debug("chatty")              // kept: address does not match
	l.Info("other")                // kept: nothing matches

	logs := tc.GetLogs()
	msgs := make([]string, 0, len(logs))
	for _, e := range logs {
		msgs = append(msgs, e.Message)
	}
	assert.DeepEqual(t, msgs, []string{"/api.Mint/MintToken", "/api.Mint/MintToken", "i", "chatty", "other"})

	l, tc = newExcludeTestLogger(t, "noisy/pkg")
	l.Debug("chatty") // dropped: address, message and level match
	l.Info("chatty")  // kept: level does not match
	logs = tc.GetLogs()
	assert.Equal(t, len(logs), 1)
	assert.Equal(t, logs[0].Level, slog.LevelInfo)
}

func TestExclude_LevelInvalid(t *testing.T) {
	err := loadExcludes(t, `exclude:
  - message: unknownLevel
    level: LOUD
  - message: offLevel
    level: OFF
  - level: INFO
  - message: spam
    level: ERROR
`)
	assert.Assert(t, errors.Is(err, ErrInvalidExclude))
	assert.Assert(t, errors.Is(err, ErrUnknownLevel))
	assert.ErrorContains(t, err, `level: unknown level "LOUD"`)
	assert.ErrorContains(t, err, `level: unknown level "OFF"`)
	assert.ErrorContains(t, err, "must set message or attrs") // level alone is not a rule

	// Rejected rules do not apply, so they cannot widen to other levels; the
	// valid rule still does.
	l, tc := newExcludeTestLogger(t, "pkg")
	l.Info("unknownLevel")
	l.Error("offLevel")
	l.Info("spam")
	l.Error("spam")
	logs := tc.GetLogs()
	msgs := make([]string, 0, len(logs))
	for _, e := range logs {
		msgs = append(msgs, e.Message)
	}
	assert.DeepEqual(t, msgs, []string{"unknownLevel", "offLevel", "spam"})
}

func TestExclude_BoundAttrsLazy(t *testing.T) {
	n := 0
	l, tc := newExcludeTestLogger(t, "pkg")
	assert.NilError(t, loadExcludes(t, "exclude:\n  - message: spam\n"))

	l = l.With("probe", countingValue{&n})
	l.Info("spam")
	l.Info("ok")
	assert.Equal(t, len(tc.GetLogs()), 1)
	assert.Equal(t, n, 1) // only the sink; no attrs rule, so never flattened
}
