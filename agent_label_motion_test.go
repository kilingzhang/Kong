package main

import (
	"kong/internal/labelmotion"
	"time"
)

func agentLabelMorphElapsedValue() time.Duration { return labelmotion.LastMorphElapsed }
