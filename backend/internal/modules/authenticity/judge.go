package authenticity

import "strings"

func judge(r *modelRun) (string, string) {
	if len(r.checks) == 0 {
		return VerdictInconclusive, "low"
	}
	hasAnyReal := 0
	for _, c := range r.checks {
		if c.Status != StatusNA {
			hasAnyReal++
		}
	}
	if hasAnyReal == 0 {
		return VerdictInconclusive, "low"
	}
	if r.errorMsg != "" {
		return VerdictError, "low"
	}
	identityMismatch := hasAnyFail(r.checks, "P4-1")
	sourceConflict := hasAnyFail(r.checks, "P2-2") &&
		(r.source.Confidence == "high" || r.source.Confidence == "medium")
	hardPass := hasAnyPass(r.checks, "P1-1", "P1-5", "P1-6", "P1-7")
	sigTamperFail := hasAnyFail(r.checks, "SG6")
	signatureStrong := hasAnyPass(r.checks, "SG4") && hasAnyPass(r.checks, "SG6")
	officialSource := r.source.Confidence == "high" &&
		!strings.Contains(r.source.Name, "网关") &&
		!strings.Contains(r.source.Name, "中转")

	if sigTamperFail {
		if identityMismatch || sourceConflict {
			return VerdictCounterfeit, "high"
		}
		return VerdictSuspicious, "medium"
	}

	builtinFail := hasAnyFail(r.checks, "BT1", "BT2", "BT3", "BT4")
	if builtinFail {
		return VerdictSuspicious, "medium"
	}
	if r.streamSuspicious {
		return VerdictSuspicious, "medium"
	}
	integrityFail := hasAnyFail(r.checks, "IN1", "IN2", "IN3", "IN4", "IN5")
	if integrityFail {
		return VerdictSuspicious, "medium"
	}

	if identityMismatch || sourceConflict {
		return VerdictSuspicious, "low"
	}
	if hardPass || officialSource || signatureStrong || hostedStrongPass(r.checks) {
		return VerdictAuthentic, "medium"
	}
	return VerdictInconclusive, "low"
}

// hostedStrongPass treats a fully successful hosted MCP / proof-page exchange as
// strong evidence, but only when every hosted hard check passed. The report
// still notes that a malicious endpoint can rewrite hosted traffic, so this is
// not treated as an absolute guarantee.
func hostedStrongPass(checks []CheckReport) bool {
	passes := 0
	for _, c := range checks {
		if c.Group != GroupHosted || c.Weight != WeightHard {
			continue
		}
		if c.Status == StatusFail {
			return false
		}
		if c.Status == StatusPass {
			passes++
		}
	}
	return passes >= 2
}

func hasAnyFail(checks []CheckReport, ids ...string) bool {
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	for _, c := range checks {
		if want[c.ID] && c.Status == StatusFail {
			return true
		}
	}
	return false
}

func hasAnyPass(checks []CheckReport, ids ...string) bool {
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	for _, c := range checks {
		if want[c.ID] && c.Status == StatusPass {
			return true
		}
	}
	return false
}
