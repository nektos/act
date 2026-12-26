package runner

import (
	"context"
	"strings"
	"testing"

	"github.com/nektos/act/pkg/exprparser"
	"github.com/nektos/act/pkg/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInheritSecretsNotMutatedOrInterpolated(t *testing.T) {
	callerWF, err := model.ReadWorkflow(strings.NewReader(`
name: caller
on: push
jobs:
  call-reusable:
    uses: ./.github/workflows/reusable.yml
    secrets: inherit
`), false)
	require.NoError(t, err)
	calleeWF, err := model.ReadWorkflow(strings.NewReader(`
name: reusable
on: workflow_call
jobs:
  work:
    runs-on: ubuntu-latest
    steps:
      - run: echo "hello"
`), false)
	require.NoError(t, err)

	original := "tok_${{invalid_expr}}_end"
	callerRC := &RunContext{
		Config: &Config{Workdir: ".", Secrets: map[string]string{"API_TOKEN": original}},
		Run:    &model.Run{JobID: "call-reusable", Workflow: callerWF},
	}
	ctx := context.Background()
	callerRC.ExprEval = callerRC.NewExpressionEvaluator(ctx)

	calleeRC := &RunContext{
		Config: &Config{Workdir: "."},
		Run:    &model.Run{JobID: "work", Workflow: calleeWF},
		caller: &caller{runContext: callerRC},
	}
	got, err := calleeRC.NewExpressionEvaluator(ctx).evaluate(ctx, "secrets.API_TOKEN", exprparser.DefaultStatusCheckNone)
	require.NoError(t, err)
	assert.Equal(t, original, got)
	assert.Equal(t, original, callerRC.Config.Secrets["API_TOKEN"])
}
