package runner

import (
	"context"
	"path/filepath"
	"testing"

	assert "github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nektos/act/pkg/model"
)

func TestMatrixExcludeUnknownKeyFailsTheRun(t *testing.T) {
	workflowPath := filepath.Join("testdata", "matrix-invalid-exclude", "push.yml")

	r, err := New(&Config{
		Workdir:   "testdata",
		EventName: "push",
	})
	require.NoError(t, err)

	planner, err := model.NewWorkflowPlanner(workflowPath, true, false)
	require.NoError(t, err)

	plan, err := planner.PlanEvent("push")
	require.NoError(t, err)

	err = r.NewPlanExecutor(plan)(context.Background())
	assert.EqualError(t, err, `workflow "push.yml", job "test": the workflow is not valid. Matrix exclude key "node" does not match any key within the matrix`)
}
