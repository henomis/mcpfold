package goja

import (
	"testing"

	"github.com/henomis/mcpfold/sandbox/sandboxtest"
)

func TestConformance(t *testing.T) { sandboxtest.Run(t, New()) }
