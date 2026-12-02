package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	log "github.com/sirupsen/logrus"
	assert "github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/nektos/act/pkg/common"
	"github.com/nektos/act/pkg/model"
)

type syncJobLoggerFactory struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (f *syncJobLoggerFactory) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.buf.Write(p)
}

func (f *syncJobLoggerFactory) WithJobLogger() *log.Logger {
	logger := log.New()
	logger.SetOutput(f)
	logger.SetLevel(log.TraceLevel)
	logger.SetFormatter(&log.JSONFormatter{})
	return logger
}

func TestSkipMatrixEvaluationWhenJobIfFalse(t *testing.T) {
	tests := []struct {
		name               string
		workflow           string
		eventName          string
		inputs             map[string]string
		matrixFilter       map[string]map[string]bool
		setupWorkflow      func(*model.Workflow)
		planJob            string
		wantErrContains    string
		wantJobResult      string
		wantDownstreamRes  string
		wantSkippedLogOnce bool
		wantEvaluated      bool
		wantMatrix         map[string][]interface{}
	}{
		{
			name:      "explicit if false skips mapping matrix expression",
			eventName: "workflow_dispatch",
			workflow: `
name: test
on: workflow_dispatch
jobs:
  define_versions:
    runs-on: ubuntu-latest
    if: false
    outputs:
      target_versions: ${{ steps.versions.outputs.target_versions }}
    steps:
      - id: versions
        run: echo 'target_versions=["v1","v2"]' >> $GITHUB_OUTPUT
  use_matrix:
    needs: define_versions
    runs-on: ubuntu-latest
    if: false
    strategy:
      matrix:
        version: ${{ fromJson(needs.define_versions.outputs.target_versions) }}
    steps:
      - id: echo
        run: echo ${{ matrix.version }}
`,
			wantJobResult:      "skipped",
			wantSkippedLogOnce: true,
		},
		{
			name:      "inputs condition false skips matrix expression on empty upstream output",
			eventName: "workflow_dispatch",
			inputs: map[string]string{
				"python_enabled": "false",
			},
			workflow: `
name: test
on:
  workflow_dispatch:
    inputs:
      python_enabled:
        type: string
        default: 'false'
jobs:
  versions:
    runs-on: ubuntu-latest
    outputs:
      python: ${{ steps.python_versions.outputs.json }}
    steps:
      - id: python_versions
        run: echo 'json=["3.11"]' >> $GITHUB_OUTPUT
  use_matrix:
    needs: versions
    runs-on: ubuntu-latest
    if: inputs.python_enabled == 'true'
    strategy:
      matrix:
        python-version: ${{ fromJSON(needs.versions.outputs.python) }}
    steps:
      - id: echo
        run: echo ${{ matrix.python-version }}
`,
			setupWorkflow: func(wf *model.Workflow) {
				wf.Jobs["versions"].Result = "success"
				wf.Jobs["versions"].Outputs = map[string]string{"python": ""}
			},
			planJob:            "use_matrix",
			wantJobResult:      "skipped",
			wantSkippedLogOnce: true,
		},
		{
			name:      "needs output condition false skips matrix expression",
			eventName: "push",
			workflow: `
name: test
on: push
jobs:
  versions:
    runs-on: ubuntu-latest
    outputs:
      python: ${{ steps.python_versions.outputs.json }}
    steps:
      - id: python_versions
        run: echo 'json=["3.11"]' >> $GITHUB_OUTPUT
  use_matrix:
    needs: versions
    runs-on: ubuntu-latest
    if: needs.versions.outputs.python != ''
    strategy:
      matrix:
        python-version: ${{ fromJSON(needs.versions.outputs.python) }}
    steps:
      - id: echo
        run: echo ${{ matrix.python-version }}
`,
			setupWorkflow: func(wf *model.Workflow) {
				wf.Jobs["versions"].Result = "success"
				wf.Jobs["versions"].Outputs = map[string]string{"python": ""}
			},
			planJob:            "use_matrix",
			wantJobResult:      "skipped",
			wantSkippedLogOnce: true,
		},
		{
			name:      "implicit default if success skips matrix when needed job is skipped",
			eventName: "push",
			workflow: `
name: test
on: push
jobs:
  define_versions:
    runs-on: ubuntu-latest
    if: false
    outputs:
      target_versions: ${{ steps.versions.outputs.target_versions }}
    steps:
      - id: versions
        run: echo 'target_versions=["v1","v2"]' >> $GITHUB_OUTPUT
  use_matrix:
    needs: define_versions
    runs-on: ubuntu-latest
    strategy:
      matrix:
        version: ${{ fromJson(needs.define_versions.outputs.target_versions) }}
    steps:
      - id: echo
        run: echo ${{ matrix.version }}
  downstream:
    needs: use_matrix
    runs-on: ubuntu-latest
    if: needs.use_matrix.result != 'skipped'
    steps:
      - id: echo
        run: echo should not run
`,
			wantJobResult:      "skipped",
			wantDownstreamRes:  "skipped",
			wantSkippedLogOnce: true,
		},
		{
			name:      "if false skips top-level scalar matrix expression",
			eventName: "push",
			workflow: `
name: test
on: push
jobs:
  define_versions:
    runs-on: ubuntu-latest
    if: false
    outputs:
      matrix: ${{ steps.versions.outputs.matrix }}
    steps:
      - id: versions
        run: echo 'matrix={"version":["v1"]}' >> $GITHUB_OUTPUT
  use_matrix:
    needs: define_versions
    runs-on: ubuntu-latest
    if: false
    strategy:
      matrix: ${{ fromJson(needs.define_versions.outputs.matrix) }}
    steps:
      - id: echo
        run: echo ${{ matrix.version }}
`,
			wantJobResult:      "skipped",
			wantSkippedLogOnce: true,
		},
		{
			name:      "if false skips static multi-entry matrix without expanding",
			eventName: "push",
			workflow: `
name: test
on: push
jobs:
  use_matrix:
    runs-on: ubuntu-latest
    if: false
    strategy:
      matrix:
        version: [v1, v2, v3]
    steps:
      - id: echo
        run: echo ${{ matrix.version }}
`,
			wantJobResult:      "skipped",
			wantSkippedLogOnce: true,
		},
		{
			name:      "if false marks job skipped even when matrix filter excludes all entries",
			eventName: "push",
			matrixFilter: map[string]map[string]bool{
				"version": {"nonexistent": true},
			},
			workflow: `
name: test
on: push
jobs:
  use_matrix:
    runs-on: ubuntu-latest
    if: false
    strategy:
      matrix:
        version: [v1, v2]
    steps:
      - id: echo
        run: echo ${{ matrix.version }}
`,
			wantJobResult:      "skipped",
			wantSkippedLogOnce: true,
		},
		{
			name:      "if false skips matrix on reusable workflow caller job",
			eventName: "push",
			workflow: `
name: test
on: push
jobs:
  define_versions:
    runs-on: ubuntu-latest
    if: false
    outputs:
      target_versions: ${{ steps.versions.outputs.target_versions }}
    steps:
      - id: versions
        run: echo 'target_versions=["v1"]' >> $GITHUB_OUTPUT
  use_matrix:
    needs: define_versions
    if: false
    uses: ./.github/workflows/called.yml
    strategy:
      matrix:
        version: ${{ fromJson(needs.define_versions.outputs.target_versions) }}
`,
			wantJobResult:      "skipped",
			wantSkippedLogOnce: true,
		},
		{
			name:      "runtime error in job if skips matrix evaluation and surfaces if error",
			eventName: "push",
			workflow: `
name: test
on: push
jobs:
  define_versions:
    runs-on: ubuntu-latest
    if: false
    outputs:
      target_versions: ${{ steps.versions.outputs.target_versions }}
    steps:
      - id: versions
        run: echo 'target_versions=["v1"]' >> $GITHUB_OUTPUT
  use_matrix:
    needs: define_versions
    runs-on: ubuntu-latest
    if: always() && fromJson('not-json')
    strategy:
      matrix:
        version: ${{ fromJson(needs.define_versions.outputs.target_versions) }}
    steps:
      - id: echo
        run: echo ${{ matrix.version }}
`,
			wantErrContains: "Error in if-expression",
		},
		{
			name:      "enabled job still evaluates matrix expression",
			eventName: "workflow_dispatch",
			inputs: map[string]string{
				"python_enabled": "true",
			},
			workflow: `
name: test
on:
  workflow_dispatch:
    inputs:
      python_enabled:
        type: string
        default: 'false'
jobs:
  versions:
    runs-on: ubuntu-latest
    outputs:
      python: ${{ steps.python_versions.outputs.json }}
    steps:
      - id: python_versions
        run: echo 'json=["3.11","3.12"]' >> $GITHUB_OUTPUT
  use_matrix:
    needs: versions
    runs-on: ubuntu-latest
    if: inputs.python_enabled == 'true'
    strategy:
      matrix:
        python-version: ${{ fromJSON(needs.versions.outputs.python) }}
    steps:
      - id: echo
        run: echo ${{ matrix.python-version }}
`,
			setupWorkflow: func(wf *model.Workflow) {
				wf.Jobs["versions"].Result = "success"
				wf.Jobs["versions"].Outputs = map[string]string{"python": `["3.11","3.12"]`}
			},
			planJob:       "use_matrix",
			wantEvaluated: true,
			wantMatrix: map[string][]interface{}{
				"python-version": {"3.11", "3.12"},
			},
		},
		{
			name:      "if always evaluates matrix even when needed job is skipped",
			eventName: "push",
			workflow: `
name: test
on: push
jobs:
  define_versions:
    runs-on: ubuntu-latest
    if: false
    steps:
      - id: versions
        run: echo skipped
  use_matrix:
    needs: define_versions
    runs-on: ubuntu-latest
    if: always()
    strategy:
      matrix:
        version: ${{ fromJson('["v1","v2"]') }}
    steps:
      - id: echo
        run: echo ${{ matrix.version }}
`,
			wantEvaluated: true,
			wantMatrix: map[string][]interface{}{
				"version": {"v1", "v2"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			origOnDecodeErr := model.OnDecodeNodeError
			var decodeErr error
			model.OnDecodeNodeError = func(_ yaml.Node, _ interface{}, err error) {
				decodeErr = err
			}
			defer func() {
				model.OnDecodeNodeError = origOnDecodeErr
			}()

			origOut := log.StandardLogger().Out
			origLevel := log.GetLevel()
			var logBuf bytes.Buffer
			log.SetOutput(&logBuf)
			log.SetLevel(log.ErrorLevel)
			defer func() {
				log.SetOutput(origOut)
				log.SetLevel(origLevel)
			}()

			wf, plan := buildTestPlan(t, tt.workflow, tt.eventName, tt.planJob, tt.setupWorkflow)

			r, err := New(&Config{
				Workdir:        t.TempDir(),
				EventName:      tt.eventName,
				Inputs:         tt.inputs,
				Matrix:         tt.matrixFilter,
				GitHubInstance: "github.com",
				Platforms:      map[string]string{},
			})
			require.NoError(t, err)

			factory := &syncJobLoggerFactory{}
			ctx := WithJobLoggerFactory(context.Background(), factory)
			ctx = common.WithLogger(ctx, log.StandardLogger())

			execErr := r.NewPlanExecutor(plan)(ctx)

			assert.NoError(t, decodeErr, "matrix YAML node should not fail decoding")
			assert.NotContains(t, logBuf.String(), "Error while evaluating matrix")
			assert.NotContains(t, logBuf.String(), "Error while get job's matrix")

			if tt.wantErrContains != "" {
				assert.ErrorContains(t, execErr, tt.wantErrContains)
			} else {
				assert.NoError(t, execErr)
			}

			if tt.wantJobResult != "" {
				assert.Equal(t, tt.wantJobResult, wf.Jobs["use_matrix"].Result)
			}
			if tt.wantDownstreamRes != "" {
				assert.Equal(t, tt.wantDownstreamRes, wf.Jobs["downstream"].Result)
			}
			if tt.wantSkippedLogOnce {
				assert.Equal(t, 1, countJobResultEntries(t, &factory.buf, "use_matrix", "skipped"))
			}
			if tt.wantEvaluated {
				assert.Equal(t, tt.wantMatrix, wf.Jobs["use_matrix"].Matrix())
			}
		})
	}
}

func buildTestPlan(t *testing.T, workflowYAML, eventName, planJob string, setup func(*model.Workflow)) (*model.Workflow, *model.Plan) {
	t.Helper()
	if setup != nil {
		wf, err := model.ReadWorkflow(strings.NewReader(workflowYAML), false)
		require.NoError(t, err)
		wf.Name = "test"
		for id := range wf.Jobs {
			wf.GetJob(id)
		}
		setup(wf)
		return wf, &model.Plan{
			Stages: []*model.Stage{
				{
					Runs: []*model.Run{
						{Workflow: wf, JobID: planJob},
					},
				},
			},
		}
	}
	planner, err := model.NewSingleWorkflowPlanner("test.yml", strings.NewReader(workflowYAML))
	require.NoError(t, err)
	plan, err := planner.PlanEvent(eventName)
	require.NoError(t, err)
	return plan.Stages[0].Runs[0].Workflow, plan
}

func countJobResultEntries(t *testing.T, buf *bytes.Buffer, jobID, jobResult string) int {
	t.Helper()
	count := 0
	scanner := bufio.NewScanner(buf)
	for scanner.Scan() {
		entry := map[string]interface{}{}
		if json.Unmarshal(scanner.Bytes(), &entry) == nil {
			if entry["jobID"] == jobID && entry["jobResult"] == jobResult {
				count++
			}
		}
	}
	require.NoError(t, scanner.Err())
	return count
}
