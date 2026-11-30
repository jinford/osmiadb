package main

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"
)

func TestAnalyzerReportsWaitsThatTestCodeWritesByHand(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), Analyzer, "a", "test/suite", "nilchannel", "bothready")
}
