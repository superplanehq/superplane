package models

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

func TestWalkAutoAdvanceStopsOnAManualOnlyStage(t *testing.T) {
	advance := true
	stages := []FactoryLineStage{
		{Key: "build", Kind: FactoryLineStagePhase, AutoAdvance: &advance},
		{Key: "review", Kind: FactoryLineStagePhase, AutoAdvance: &advance},
		{Key: "ship", Kind: FactoryLineStagePhase, AutoAdvance: &advance},
	}
	steps := []FactoryLineStep{{
		StageKey: "review", StartMode: "manual", AppID: uuid.New(),
	}}

	landed, ids, closes := walkAutoAdvance(stages, steps, stages[0])

	assert.Equal(t, "review", landed.Key)
	assert.Empty(t, ids)
	assert.False(t, closes)
}
