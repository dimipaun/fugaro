package infra

import (
	"context"
	"io"
)

// PlanTeardown is a stub until the teardown is wired: it plans nothing.
func PlanTeardown(context.Context, TeardownInput) (TeardownPlan, error) { return TeardownPlan{}, nil }

// Quiesce pauses the cloud orchestrator's scheduler job. A stub: does nothing.
func Quiesce(context.Context, TeardownPlan) error { return nil }

// ApplyTeardown deletes what the plan names. A stub: does nothing.
func ApplyTeardown(context.Context, TeardownPlan, io.Writer) error { return nil }
