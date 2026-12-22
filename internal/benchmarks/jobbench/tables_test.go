package jobbench

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

// The hashes below are SHA-256 over the canonical field/key+text dump of the
// Python originals in harness2/benchmarks/jobbench.py (JOBBENCH_BASE,
// JOBBENCH_DOMAINS, JOBBENCH_PROFESSIONS). Any text or ordering drift fails.
func TestJobBenchTableParity(t *testing.T) {
	fields := []struct{ name, value string }{
		{"work", JobBenchBase.Work},
		{"domain_word", JobBenchBase.DomainWord},
		{"deliverable_word", JobBenchBase.DeliverableWord},
		{"inv_levers", JobBenchBase.InvLevers},
		{"dom_levers", JobBenchBase.DomLevers},
		{"yardstick", JobBenchBase.Yardstick},
		{"selection_checks", JobBenchBase.SelectionChecks},
		{"selection_lead", JobBenchBase.SelectionLead},
		{"selection_conformance", JobBenchBase.SelectionConformance},
		{"prompt_pack", JobBenchBase.PromptPack},
		{"domain_guidance", JobBenchBase.DomainGuidance},
	}
	h := sha256.New()
	for _, f := range fields {
		h.Write([]byte(f.name + "\x00" + f.value + "\x00"))
	}
	if got, want := hex.EncodeToString(h.Sum(nil)), "eaaa9ec2ce791ad0b6f605c0ab88c9c033590d26712d92a9bd2aa7e44b761e1c"; got != want {
		t.Errorf("JOBBENCH_BASE hash = %s, want %s", got, want)
	}

	tableHash := func(tbl []tableEntry) string {
		h := sha256.New()
		for _, e := range tbl {
			h.Write([]byte(e.Key + "\x00" + e.Text + "\x00"))
		}
		return hex.EncodeToString(h.Sum(nil))
	}
	if got, want := tableHash(JobBenchDomains), "f9043dd1f1166b512ec3a7e65848f9f9777538d5c137e5dc11c09743dac1350e"; got != want {
		t.Errorf("JOBBENCH_DOMAINS hash = %s, want %s", got, want)
	}
	if len(JobBenchDomains) != 7 {
		t.Errorf("JOBBENCH_DOMAINS len = %d, want 7", len(JobBenchDomains))
	}
	if got, want := tableHash(JobBenchProfessions), "1969dfd2b656a6a33716cf67d8f9df1d37619406b440bc80798ae67a009dbadd"; got != want {
		t.Errorf("JOBBENCH_PROFESSIONS hash = %s, want %s", got, want)
	}
	if len(JobBenchProfessions) != 35 {
		t.Errorf("JOBBENCH_PROFESSIONS len = %d, want 35", len(JobBenchProfessions))
	}
}

func TestNormAndLookup(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Business / Financial Ops", "business_financial_ops"},
		{"  __Hello--World!!  ", "hello_world"},
		{"", ""},
	}
	for _, c := range cases {
		if got := norm(c.in); got != c.want {
			t.Errorf("norm(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	exact := lookup(JobBenchDomains, "Management")
	if exact == "" {
		t.Fatal("exact lookup failed")
	}
	normalised := lookup(JobBenchDomains, "business-financial ops")
	if normalised == "" || normalised == exact {
		t.Fatalf("normalised lookup failed: %q", normalised)
	}
	if got := lookup(JobBenchDomains, "no-such-domain"); got != "" {
		t.Fatalf("unknown lookup = %q", got)
	}
	if got := lookup(JobBenchProfessions, "Lawyers"); got == "" {
		t.Fatal("profession lookup should be case-insensitive")
	}
}

func TestJobBenchPromptsOverlay(t *testing.T) {
	base := JobBenchPrompts("", "")
	if base.DomainGuidance != "" {
		t.Fatalf("empty overlay guidance = %q", base.DomainGuidance)
	}
	withProf := JobBenchPrompts("", "lawyers")
	if withProf.DomainGuidance != lookup(JobBenchProfessions, "lawyers") {
		t.Fatalf("profession overlay: %q", withProf.DomainGuidance)
	}
	withBoth := JobBenchPrompts("Management", "lawyers")
	want := lookup(JobBenchDomains, "Management") + "\n\n" + lookup(JobBenchProfessions, "lawyers")
	if withBoth.DomainGuidance != want {
		t.Fatalf("combined overlay:\n got %q\nwant %q", withBoth.DomainGuidance, want)
	}
}
