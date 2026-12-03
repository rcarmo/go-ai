package main

import "testing"

func expectedReport() report {
	r := report{
		Pin:                       pinnedCommit,
		TestedRuntimeBase:         testedRuntimeBase,
		SuiteSHA256:               pinnedSuiteSHA256,
		InputFiles:                189,
		Files:                     144,
		Resources:                 45,
		Vectors:                   4213,
		KnownFailures:             9,
		PassedUpstream:            4212,
		PassedOfficial:            4205,
		PassedErrorAgreement:      4213,
		KnownFailureParity:        8,
		InheritedExpectedFailures: 8,
		ResolvedUpstreamXFailures: 1,
		UnexpectedByKind:          map[string]int{},
		Unexpected:                []unexpected{},
	}
	for id, want := range expectedDispositions {
		want.ID = id
		r.ExpectedFailureDispositions = append(r.ExpectedFailureDispositions, want)
	}
	return r
}

func TestMatchesExpectedAcceptsFrozenDispositionSet(t *testing.T) {
	if !expectedReport().matchesExpected() {
		t.Fatal("frozen expected report rejected")
	}
}

func TestMatchesExpectedRejectsSwappedDispositionKinds(t *testing.T) {
	r := expectedReport()
	var resolved, inherited int
	for i := range r.ExpectedFailureDispositions {
		switch r.ExpectedFailureDispositions[i].Kind {
		case "resolved_upstream_expected_failure":
			resolved = i
		case "inherited_upstream_expected_failure":
			inherited = i
		}
	}
	r.ExpectedFailureDispositions[resolved].Kind, r.ExpectedFailureDispositions[inherited].Kind =
		r.ExpectedFailureDispositions[inherited].Kind, r.ExpectedFailureDispositions[resolved].Kind
	if r.matchesExpected() {
		t.Fatal("swapped exact dispositions accepted")
	}
}

func TestMatchesExpectedRejectsChangedDispositionValues(t *testing.T) {
	r := expectedReport()
	for i := range r.ExpectedFailureDispositions {
		if r.ExpectedFailureDispositions[i].ID == resolvedCrossDraft {
			r.ExpectedFailureDispositions[i].Go = true
			break
		}
	}
	if r.matchesExpected() {
		t.Fatal("changed resolved cross-draft disposition accepted")
	}
}

func TestVerifyPinnedDigestRejectsMismatch(t *testing.T) {
	if err := verifyPinnedDigest(pinnedSuiteSHA256); err != nil {
		t.Fatalf("pinned digest rejected: %v", err)
	}
	if err := verifyPinnedDigest("0000000000000000000000000000000000000000000000000000000000000000"); err == nil {
		t.Fatal("wrong digest accepted")
	}
}
