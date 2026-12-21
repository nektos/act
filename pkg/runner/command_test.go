package runner

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
	"github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"

	"github.com/nektos/act/pkg/common"
	"github.com/nektos/act/pkg/model"
)

func TestSetEnv(t *testing.T) {
	a := assert.New(t)
	ctx := context.Background()
	rc := new(RunContext)
	rc.Env = map[string]string{"ACTIONS_ALLOW_UNSECURE_COMMANDS": "true"}
	handler := rc.commandHandler(ctx)

	handler("::set-env name=x::valz\n")
	a.Equal("valz", rc.Env["x"])
}

func TestSetEnvBlocked(t *testing.T) {
	a := assert.New(t)
	ctx := context.Background()
	rc := new(RunContext)
	handler := rc.commandHandler(ctx)

	handler("::set-env name=x::valz\n")
	a.Equal("", rc.Env["x"])
}

func TestSetOutput(t *testing.T) {
	a := assert.New(t)
	ctx := context.Background()
	rc := new(RunContext)
	rc.StepResults = make(map[string]*model.StepResult)
	handler := rc.commandHandler(ctx)

	rc.CurrentStep = "my-step"
	rc.StepResults[rc.CurrentStep] = &model.StepResult{
		Outputs: make(map[string]string),
	}
	handler("::set-output name=x::valz\n")
	a.Equal("valz", rc.StepResults["my-step"].Outputs["x"])

	handler("::set-output name=x::percent2%25\n")
	a.Equal("percent2%", rc.StepResults["my-step"].Outputs["x"])

	handler("::set-output name=x::percent2%25%0Atest\n")
	a.Equal("percent2%\ntest", rc.StepResults["my-step"].Outputs["x"])

	handler("::set-output name=x::percent2%25%0Atest another3%25test\n")
	a.Equal("percent2%\ntest another3%test", rc.StepResults["my-step"].Outputs["x"])

	handler("::set-output name=x%3A::percent2%25%0Atest\n")
	a.Equal("percent2%\ntest", rc.StepResults["my-step"].Outputs["x:"])

	handler("::set-output name=x%3A%2C%0A%25%0D%3A::percent2%25%0Atest\n")
	a.Equal("percent2%\ntest", rc.StepResults["my-step"].Outputs["x:,\n%\r:"])
}

func TestAddpath(t *testing.T) {
	a := assert.New(t)
	ctx := context.Background()
	rc := new(RunContext)
	rc.Env = map[string]string{"ACTIONS_ALLOW_UNSECURE_COMMANDS": "true"}
	handler := rc.commandHandler(ctx)

	handler("::add-path::/zoo\n")
	a.Equal("/zoo", rc.ExtraPath[0])

	handler("::add-path::/boo\n")
	a.Equal("/boo", rc.ExtraPath[0])
}

func TestAddPathBlocked(t *testing.T) {
	a := assert.New(t)
	ctx := context.Background()
	rc := new(RunContext)
	handler := rc.commandHandler(ctx)

	handler("::add-path::/zoo\n")
	a.Empty(rc.ExtraPath)
}

func TestStopCommands(t *testing.T) {
	logger, hook := test.NewNullLogger()

	a := assert.New(t)
	ctx := common.WithLogger(context.Background(), logger)
	rc := new(RunContext)
	rc.Env = map[string]string{"ACTIONS_ALLOW_UNSECURE_COMMANDS": "true"}
	handler := rc.commandHandler(ctx)

	handler("::set-env name=x::valz\n")
	a.Equal("valz", rc.Env["x"])
	handler("::stop-commands::my-end-token\n")
	handler("::set-env name=x::abcd\n")
	a.Equal("valz", rc.Env["x"])
	handler("::my-end-token::\n")
	handler("::set-env name=x::abcd\n")
	a.Equal("abcd", rc.Env["x"])

	messages := make([]string, 0)
	for _, entry := range hook.AllEntries() {
		messages = append(messages, entry.Message)
	}

	a.Contains(messages, "  \U00002699  ::set-env name=x::abcd\n")
}

func TestAddpathADO(t *testing.T) {
	a := assert.New(t)
	ctx := context.Background()
	rc := new(RunContext)
	rc.Env = map[string]string{"ACTIONS_ALLOW_UNSECURE_COMMANDS": "true"}
	handler := rc.commandHandler(ctx)

	handler("##[add-path]/zoo\n")
	a.Equal("/zoo", rc.ExtraPath[0])

	handler("##[add-path]/boo\n")
	a.Equal("/boo", rc.ExtraPath[0])
}

func TestAddmask(t *testing.T) {
	logger, hook := test.NewNullLogger()

	a := assert.New(t)
	ctx := context.Background()
	loggerCtx := common.WithLogger(ctx, logger)

	rc := new(RunContext)
	handler := rc.commandHandler(loggerCtx)
	handler("::add-mask::my-secret-value\n")

	a.Equal("  \U00002699  ***", hook.LastEntry().Message)
	a.NotEqual("  \U00002699  *my-secret-value", hook.LastEntry().Message)
}

// based on https://stackoverflow.com/a/10476304
func captureOutput(t *testing.T, f func()) string {
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w

	f()

	outC := make(chan string)

	go func() {
		var buf bytes.Buffer
		_, err := io.Copy(&buf, r)
		if err != nil {
			a := assert.New(t)
			a.Fail("io.Copy failed")
		}
		outC <- buf.String()
	}()

	w.Close()
	os.Stdout = old
	out := <-outC

	return out
}

// setLogLevel sets the global logrus level for the duration of the test and
// restores the previous level afterwards, so tests do not depend on (or leak)
// the level left behind by other tests.
func setLogLevel(t *testing.T, level log.Level) {
	t.Helper()
	old := log.GetLevel()
	log.SetLevel(level)
	t.Cleanup(func() { log.SetLevel(old) })
}

func TestAddmaskUsemask(t *testing.T) {
	rc := new(RunContext)
	rc.StepResults = make(map[string]*model.StepResult)
	rc.CurrentStep = "my-step"
	rc.StepResults[rc.CurrentStep] = &model.StepResult{
		Outputs: make(map[string]string),
	}

	a := assert.New(t)

	config := &Config{
		Secrets:         map[string]string{},
		InsecureSecrets: false,
	}

	re := captureOutput(t, func() {
		ctx := context.Background()
		ctx = WithJobLogger(ctx, "0", "testjob", config, &rc.Masks, map[string]interface{}{})

		handler := rc.commandHandler(ctx)
		handler("::add-mask::secret\n")
		handler("::set-output:: token=secret\n")
	})

	a.Equal("[testjob]   \U00002699  ***\n[testjob]   \U00002699  ::set-output:: = token=***\n", re)
}

func TestSaveState(t *testing.T) {
	rc := &RunContext{
		CurrentStep: "step",
		StepResults: map[string]*model.StepResult{},
	}

	ctx := context.Background()

	handler := rc.commandHandler(ctx)
	handler("::save-state name=state-name::state-value\n")

	assert.Equal(t, "state-value", rc.IntraActionState["step"]["state-name"])
}

func TestDebugCommandHiddenByDefault(t *testing.T) {
	// Without --verbose the level is info, so a plain ::debug:: line is dropped.
	setLogLevel(t, log.InfoLevel)
	rc := new(RunContext)
	a := assert.New(t)

	out := captureOutput(t, func() {
		ctx := WithJobLogger(context.Background(), "0", "testjob", &Config{}, &rc.Masks, map[string]interface{}{})
		handler := rc.commandHandler(ctx)
		handler("::debug::noisy details\n")
	})

	a.Equal("", out)
}

func TestDebugCommandShownWithActionsStepDebug(t *testing.T) {
	tables := []struct {
		name   string
		env    map[string]string
		config *Config
	}{
		{"secret", nil, &Config{Secrets: map[string]string{"ACTIONS_STEP_DEBUG": "true"}}},
		{"var", nil, &Config{Vars: map[string]string{"ACTIONS_STEP_DEBUG": "TRUE"}}},
		{"config env", nil, &Config{Env: map[string]string{"ACTIONS_STEP_DEBUG": "true"}}},
		{"job env", map[string]string{"ACTIONS_STEP_DEBUG": "true"}, &Config{}},
	}

	for _, table := range tables {
		t.Run(table.name, func(t *testing.T) {
			rc := &RunContext{Config: table.config, Env: table.env}
			a := assert.New(t)

			out := captureOutput(t, func() {
				ctx := WithJobLogger(context.Background(), "0", "testjob", table.config, &rc.Masks, map[string]interface{}{})
				handler := rc.commandHandler(ctx)
				handler("::debug::useful details\n")
			})

			a.Equal("[testjob]   \U0001F4AC  ::debug::useful details\n", out)
		})
	}
}

func TestDebugCommandNotShownWhenStepDebugFalse(t *testing.T) {
	setLogLevel(t, log.InfoLevel)
	rc := &RunContext{Config: &Config{Secrets: map[string]string{"ACTIONS_STEP_DEBUG": "false"}}}
	a := assert.New(t)

	out := captureOutput(t, func() {
		ctx := WithJobLogger(context.Background(), "0", "testjob", rc.Config, &rc.Masks, map[string]interface{}{})
		handler := rc.commandHandler(ctx)
		handler("::debug::noisy details\n")
	})

	a.Equal("", out)
}

func TestDebugCommandJSONLoggerMasksSecrets(t *testing.T) {
	config := &Config{
		JSONLogger: true,
		Secrets:    map[string]string{"ACTIONS_STEP_DEBUG": "true", "TOKEN": "s3cr3t-value"},
	}
	rc := &RunContext{Config: config}
	a := assert.New(t)

	out := captureOutput(t, func() {
		ctx := WithJobLogger(context.Background(), "0", "testjob", config, &rc.Masks, map[string]interface{}{})
		handler := rc.commandHandler(ctx)
		handler("::debug::token is s3cr3t-value\n")
	})

	a.Contains(out, "token is ***")
	a.NotContains(out, "s3cr3t-value")
}

func TestDebugCommandMasksEscapedSecrets(t *testing.T) {
	config := &Config{
		Secrets: map[string]string{"ACTIONS_STEP_DEBUG": "true", "TOKEN": "s3cr%et"},
	}
	rc := &RunContext{Config: config}
	a := assert.New(t)

	out := captureOutput(t, func() {
		ctx := WithJobLogger(context.Background(), "0", "testjob", config, &rc.Masks, map[string]interface{}{})
		handler := rc.commandHandler(ctx)
		// A command's data is encoded, so the secret arrives as s3cr%25et.
		handler("::debug::token is s3cr%25et\n")
		handler("::add-mask::multi%0Aline\n")
		handler("::debug::value is multi%0Aline\n")
	})

	a.Contains(out, "token is ***")
	a.Contains(out, "value is ***")
	a.NotContains(out, "s3cr%25et")
	a.NotContains(out, "s3cr%et")
	a.NotContains(out, "multi%0Aline")
}

func TestEscapeCommandProperty(t *testing.T) {
	tables := []struct {
		in   string
		want string
	}{
		{"plain", "plain"},
		{"a:b,c", "a%3Ab%2Cc"},
		{"50%:x", "50%25%3Ax"},
		{"%3A", "%253A"},
		{"multi\r\nline:,", "multi%0D%0Aline%3A%2C"},
	}

	for _, table := range tables {
		t.Run(table.in, func(t *testing.T) {
			got := escapeCommandProperty(table.in)
			assert.Equal(t, table.want, got)
			// unescapeCommandProperty applies its replacements in map order, so
			// only inputs without a literal '%' round-trip deterministically.
			if !strings.Contains(table.in, "%") {
				assert.Equal(t, table.in, unescapeCommandProperty(got))
			}
		})
	}
}

func TestMaskValuesPropertyEncodedSecrets(t *testing.T) {
	tables := []struct {
		name    string
		message string
		secrets []string
		masks   []string
		want    string
	}{
		{"colon", "file=user%3Apass", []string{"user:pass"}, nil, "file=***"},
		{"comma", "title=a%2Cb", []string{"a,b"}, nil, "title=***"},
		{"colon comma percent newline", "x=p%25%3Aq%2Cr%0As", []string{"p%:q,r\ns"}, nil, "x=***"},
		{"add-mask value", "x=m%3An", nil, []string{"m:n"}, "x=***"},
		{"all encodings in one line", "raw u:p data u:p prop u%3Ap", []string{"u:p"}, nil, "raw *** data *** prop ***"},
		{"no colon or comma", "x=plain", []string{"plain"}, nil, "x=***"},
		{"unrelated encoded text kept", "x=a%3Ab", []string{"zz:zz"}, nil, "x=a%3Ab"},
	}

	for _, table := range tables {
		t.Run(table.name, func(t *testing.T) {
			assert.Equal(t, table.want, maskValues(table.message, table.secrets, table.masks))
		})
	}
}

func TestDebugCommandMasksPropertyEncodedSecrets(t *testing.T) {
	config := &Config{
		Secrets: map[string]string{"ACTIONS_STEP_DEBUG": "true", "TOKEN": "user:pa,ss%1"},
	}
	rc := &RunContext{Config: config}
	a := assert.New(t)

	out := captureOutput(t, func() {
		ctx := WithJobLogger(context.Background(), "0", "testjob", config, &rc.Masks, map[string]interface{}{})
		handler := rc.commandHandler(ctx)
		// Property values encode ':' as %3A and ',' as %2C on top of the data encoding.
		handler("::debug file=user%3Apa%2Css%251,line=1::token in property\n")
		handler("::add-mask::mask:with,punct\n")
		handler("::debug title=mask%3Awith%2Cpunct::masked title\n")
	})

	a.Contains(out, "::debug file=***,line=1::token in property")
	a.Contains(out, "::debug title=***::masked title")
	for _, leaked := range []string{
		"user%3Apa%2Css%251", "user:pa,ss%1", "user%3A", "pa%2Css",
		"mask%3Awith%2Cpunct", "mask:with,punct", "%3Awith", "%2Cpunct",
	} {
		a.NotContains(out, leaked)
	}
}

func TestDebugCommandShownInCompositeWithSecretStepDebug(t *testing.T) {
	parent := &RunContext{Config: &Config{Secrets: map[string]string{"ACTIONS_STEP_DEBUG": "true"}}}
	// composite run contexts get a copy of the config without secrets
	rc := &RunContext{Config: &Config{}, Parent: parent}
	a := assert.New(t)

	out := captureOutput(t, func() {
		ctx := WithJobLogger(context.Background(), "0", "testjob", rc.Config, &rc.Masks, map[string]interface{}{})
		handler := rc.commandHandler(ctx)
		handler("::debug::from composite\n")
	})

	a.Equal("[testjob]   \U0001F4AC  ::debug::from composite\n", out)
}

func TestStepDebugEnabledPrecedence(t *testing.T) {
	const name = "ACTIONS_STEP_DEBUG"
	tables := []struct {
		name   string
		env    map[string]string
		config *Config
		want   bool
	}{
		{"unset", nil, &Config{}, false},
		{"nil config", nil, nil, false},
		{"secret false beats var true", nil, &Config{Secrets: map[string]string{name: "false"}, Vars: map[string]string{name: "true"}}, false},
		{"secret false beats job env true", map[string]string{name: "true"}, &Config{Secrets: map[string]string{name: "false"}}, false},
		{"secret false beats config env true", nil, &Config{Secrets: map[string]string{name: "false"}, Env: map[string]string{name: "true"}}, false},
		{"secret true beats var false", nil, &Config{Secrets: map[string]string{name: "true"}, Vars: map[string]string{name: "false"}}, true},
		{"blank secret falls back to var", nil, &Config{Secrets: map[string]string{name: "  "}, Vars: map[string]string{name: "true"}}, true},
		{"var false beats job env true", map[string]string{name: "true"}, &Config{Vars: map[string]string{name: "false"}}, false},
		{"blank var falls back to env", map[string]string{name: "true"}, &Config{Vars: map[string]string{name: ""}}, true},
		{"job env false beats config env true", map[string]string{name: "false"}, &Config{Env: map[string]string{name: "true"}}, false},
		{"non-true secret is off", nil, &Config{Secrets: map[string]string{name: "yes"}, Vars: map[string]string{name: "true"}}, false},
	}

	for _, table := range tables {
		t.Run(table.name, func(t *testing.T) {
			rc := &RunContext{Config: table.config, Env: table.env}
			assert.Equal(t, table.want, rc.stepDebugEnabled())
		})
	}
}

func TestStepDebugEnabledCompositePrecedence(t *testing.T) {
	const name = "ACTIONS_STEP_DEBUG"
	// composite run contexts get a copy of the parent's config without secrets
	// and their env is built from the step's env.
	composite := func(parent *RunContext, env map[string]string) *RunContext {
		configCopy := *parent.Config
		configCopy.Secrets = nil
		return &RunContext{Config: &configCopy, Env: env, Parent: parent}
	}

	tables := []struct {
		name   string
		parent *RunContext
		env    map[string]string
		want   bool
	}{
		{"parent secret false beats composite env true",
			&RunContext{Config: &Config{Secrets: map[string]string{name: "false"}}}, map[string]string{name: "true"}, false},
		{"parent secret false beats var true",
			&RunContext{Config: &Config{Secrets: map[string]string{name: "false"}, Vars: map[string]string{name: "true"}}}, nil, false},
		{"parent secret true beats composite env false",
			&RunContext{Config: &Config{Secrets: map[string]string{name: "true"}}}, map[string]string{name: "false"}, true},
		{"var true without secret",
			&RunContext{Config: &Config{Vars: map[string]string{name: "true"}}}, nil, true},
		{"composite env false beats parent env true",
			&RunContext{Config: &Config{}, Env: map[string]string{name: "true"}}, map[string]string{name: "false"}, false},
		{"parent env used when composite env is unset",
			&RunContext{Config: &Config{}, Env: map[string]string{name: "true"}}, map[string]string{}, true},
	}

	for _, table := range tables {
		t.Run(table.name, func(t *testing.T) {
			assert.Equal(t, table.want, composite(table.parent, table.env).stepDebugEnabled())
		})
	}
}

func TestDebugCommandHiddenWhenSecretFalseAndVarTrue(t *testing.T) {
	setLogLevel(t, log.InfoLevel)
	rc := &RunContext{
		Config: &Config{
			Secrets: map[string]string{"ACTIONS_STEP_DEBUG": "false"},
			Vars:    map[string]string{"ACTIONS_STEP_DEBUG": "true"},
		},
		Env: map[string]string{"ACTIONS_STEP_DEBUG": "true"},
	}

	out := captureOutput(t, func() {
		ctx := WithJobLogger(context.Background(), "0", "testjob", rc.Config, &rc.Masks, map[string]interface{}{})
		handler := rc.commandHandler(ctx)
		handler("::debug::noisy details\n")
	})

	assert.Equal(t, "", out)
}

func TestMaskValuesOverlappingMatches(t *testing.T) {
	tables := []struct {
		name    string
		message string
		secrets []string
		masks   []string
		want    string
	}{
		{"overlap at different offsets, property encoded", "xyz%3Aw", []string{"xyz", "z:w"}, nil, "***"},
		{"overlap at different offsets, reversed order", "xyz%3Aw", []string{"z:w", "xyz"}, nil, "***"},
		{"overlap across secret and add-mask", "xyz%3Aw", []string{"xyz"}, []string{"z:w"}, "***"},
		{"overlap of raw values", "pre abcd post", []string{"abc", "bcd"}, nil, "pre *** post"},
		{"chain of overlaps", "abcdef", []string{"abc", "cde", "ef"}, nil, "***"},
		{"overlapping occurrences of one value", "aaa", []string{"aa"}, nil, "***"},
		{"nested value", "xabcx", []string{"abc", "b"}, nil, "x***x"},
		{"adjacent values stay separate", "abcdef", []string{"abc", "def"}, nil, "******"},
		{"adjacent occurrences of one value stay separate", "abab", []string{"ab"}, nil, "******"},
		{"separate matches", "a1 b a1", []string{"a1"}, nil, "*** b ***"},
		{"value longer than message", "ab", []string{"abc"}, nil, "ab"},
		{"no values", "plain", nil, nil, "plain"},
		{"empty message", "", []string{"x"}, nil, ""},
	}

	for _, table := range tables {
		t.Run(table.name, func(t *testing.T) {
			assert.Equal(t, table.want, maskValues(table.message, table.secrets, table.masks))
		})
	}
}

func TestDebugCommandMasksOverlappingSecrets(t *testing.T) {
	config := &Config{
		Secrets: map[string]string{"ACTIONS_STEP_DEBUG": "true", "A": "xyz", "B": "z:w"},
	}
	rc := &RunContext{Config: config}
	a := assert.New(t)

	out := captureOutput(t, func() {
		ctx := WithJobLogger(context.Background(), "0", "testjob", config, &rc.Masks, map[string]interface{}{})
		handler := rc.commandHandler(ctx)
		handler("::debug file=xyz%3Aw::overlap\n")
	})

	a.Contains(out, "::debug file=***::overlap")
	a.NotContains(out, "%3Aw")
}
