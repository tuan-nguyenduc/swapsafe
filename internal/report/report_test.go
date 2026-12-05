package report

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"text/tabwriter"

	api "github.com/tuan-nguyenduc/swapsafe/pkg/api/v1alpha1"
)

func results(findings ...api.Finding) api.Results {
	res := api.NewResults(api.Metadata{Version: "v0.1.0"})
	res.Routes = []api.RouteSpec{{ID: "shop/web/h/"}}
	res.TestCases = []api.TestCase{{
		ID:      "tc1",
		RouteID: "shop/web/h/",
		Request: api.RequestSpec{Method: "GET", Scheme: "http", Path: "/"},
	}}
	res.Findings = findings
	return res
}

func TestTableNoFindings(t *testing.T) {
	t.Parallel()

	var out strings.Builder
	if err := Table(&out, results()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "No differences") {
		t.Errorf("a clean run must say so plainly, got:\n%s", out.String())
	}
}

func TestTableOrdersBySeverity(t *testing.T) {
	t.Parallel()

	var out strings.Builder
	err := Table(&out, results(
		api.Finding{RouteID: "shop/web/h/", Severity: api.SeverityInfo, Aspect: "annotation"},
		api.Finding{RouteID: "shop/web/h/", Severity: api.SeverityCritical, Aspect: api.AspectStatus, TestCaseID: "tc1"},
		api.Finding{RouteID: "shop/web/h/", Severity: api.SeverityMinor, Aspect: "header:x"},
	))
	if err != nil {
		t.Fatal(err)
	}

	body := out.String()
	critical, minor, info := strings.Index(body, "critical"), strings.Index(body, "minor"), strings.Index(body, "info")
	if critical >= minor || minor >= info {
		t.Errorf("findings are not most-severe-first:\n%s", body)
	}
	if !strings.Contains(body, "3 findings: 1 critical, 1 minor, 1 info.") {
		t.Errorf("summary line is wrong:\n%s", body)
	}
}

// Two test cases on one route can fail identically; the table has to say
// which request each row came from.
func TestTableNamesTheRequest(t *testing.T) {
	t.Parallel()

	var out strings.Builder
	err := Table(&out, results(
		api.Finding{RouteID: "shop/web/h/", TestCaseID: "tc1", Severity: api.SeverityCritical, Aspect: api.AspectStatus},
		api.Finding{RouteID: "shop/web/h/", Severity: api.SeverityCritical, Aspect: api.AspectRoute},
	))
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(out.String(), "GET http /") {
		t.Errorf("the request is missing from the table:\n%s", out.String())
	}
	// A route finding had no request, and must not borrow one.
	if strings.Count(out.String(), "GET http /") != 1 {
		t.Errorf("a finding with no test case was given a request:\n%s", out.String())
	}
}

func TestTableDeduplicatesHints(t *testing.T) {
	t.Parallel()

	const hint = "set a RequestRedirect filter"
	var out strings.Builder
	err := Table(&out, results(
		api.Finding{RouteID: "a", Severity: api.SeverityMajor, Aspect: "header:location", Hint: hint},
		api.Finding{RouteID: "b", Severity: api.SeverityMajor, Aspect: "header:location", Hint: hint},
	))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String(), hint); n != 1 {
		t.Errorf("hint printed %d times, want 1: repeating it is how a report stops being read", n)
	}
}

func TestJSONIsReadableAndVersioned(t *testing.T) {
	t.Parallel()

	var out strings.Builder
	if err := JSON(&out, results(api.Finding{RouteID: "a", Severity: api.SeverityMajor})); err != nil {
		t.Fatal(err)
	}

	var back api.Results
	if err := json.Unmarshal([]byte(out.String()), &back); err != nil {
		t.Fatalf("output is not valid json: %v", err)
	}
	if back.APIVersion != api.APIVersion {
		t.Errorf("apiVersion = %q, want %q", back.APIVersion, api.APIVersion)
	}
	if !strings.Contains(out.String(), "\n  ") {
		t.Error("json is not indented; it has to survive review in a diff")
	}
}

func TestWriteRejectsUnknownFormat(t *testing.T) {
	t.Parallel()

	var out strings.Builder
	err := Write(&out, "yaml", results(), Options{})
	if err == nil {
		t.Fatal("an unknown format was accepted")
	}
	if !strings.Contains(err.Error(), "table") {
		t.Errorf("the error does not list what is supported: %v", err)
	}
}

func TestScanTable(t *testing.T) {
	t.Parallel()

	routes := []api.RouteSpec{
		{ID: "shop/web/h/", Target: &api.ObjectRef{Kind: "HTTPRoute", Namespace: "shop", Name: "web"}},
		{ID: "shop/admin/h/"},
	}
	rules := func(api.RouteSpec) []string { return []string{"baseline"} }

	var out strings.Builder
	if err := ScanTable(&out, routes, rules, nil); err != nil {
		t.Fatal(err)
	}

	body := out.String()
	if !strings.Contains(body, "HTTPRoute shop/web") {
		t.Errorf("the paired target is missing:\n%s", body)
	}
	if !strings.Contains(body, "MISSING") {
		t.Errorf("an unpaired route must stand out:\n%s", body)
	}
	if !strings.Contains(body, "nothing to flag before probing") {
		t.Errorf("a clean scan must say so:\n%s", body)
	}
}

func TestTruncateKeepsTheColumnReadable(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("x", 200)
	var out strings.Builder
	if err := Table(&out, results(api.Finding{RouteID: "a", Severity: api.SeverityMajor, Baseline: long})); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), long) {
		t.Error("a 200 character value was printed in full")
	}
	if !strings.Contains(out.String(), "…") {
		t.Error("truncation is not marked")
	}
}

// Colour is for a person at a terminal. A pipe, a file or a CI log gets
// plain text, and so does anyone who set NO_COLOR.
func TestNoColourWhenNotATerminal(t *testing.T) {
	t.Parallel()

	var out strings.Builder
	err := Table(&out, results(
		api.Finding{RouteID: "a", Severity: api.SeverityCritical, Aspect: api.AspectStatus},
	))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "\033[") {
		t.Errorf("escape sequences written to a non-terminal:\n%q", out.String())
	}
	if strings.ContainsRune(out.String(), '\xff') {
		t.Errorf("tabwriter escape characters leaked into the output:\n%q", out.String())
	}
}

func TestPaletteRespectsNoColor(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()

	// Even a real file is not a terminal, so this is belt and braces; what it
	// pins is that NO_COLOR wins before anything else is considered.
	t.Setenv("NO_COLOR", "1")
	if newPalette(f).on {
		t.Error("NO_COLOR was ignored")
	}
}

// Colour is applied after the table is laid out, so stripping it again must
// give back exactly the plain table. Anything else means a coloured column
// has been pushed out by the width of its own escape codes.
func TestColourDoesNotMoveColumns(t *testing.T) {
	t.Parallel()

	var plain bytes.Buffer
	tw := tabwriter.NewWriter(&plain, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "SEVERITY\tROUTE\tCANDIDATE")
	_, _ = fmt.Fprintf(tw, "critical\tlong-route-id\t%s\n", api.ValueAbsent)
	_, _ = fmt.Fprintf(tw, "info\tshort\tx\n")
	if err := tw.Flush(); err != nil {
		t.Fatal(err)
	}

	coloured := palette{on: true}.colorizeTable(plain.String(), severityTokens)
	if coloured == plain.String() {
		t.Fatal("nothing was coloured")
	}
	if got := stripANSI(coloured); got != plain.String() {
		t.Errorf("colour changed the layout:\n got: %q\nwant: %q", got, plain.String())
	}
}

func TestColourMarksWhatMatters(t *testing.T) {
	t.Parallel()

	table := "SEVERITY  ROUTE\ncritical  a\ninfo      b\n"
	got := palette{on: true}.colorizeTable(table, severityTokens)

	for _, want := range []string{ansiBold, ansiRed, ansiDim} {
		if !strings.Contains(got, want) {
			t.Errorf("missing attribute %q in:\n%q", want, got)
		}
	}
	if !strings.Contains(palette{on: true}.colorizeScanTable("ROUTE\nx  MISSING\n"), ansiRed) {
		t.Error("MISSING is not marked in the scan table")
	}
}

var ansiPattern = regexp.MustCompile("\x1b\\[[0-9;]*m")

func stripANSI(s string) string { return ansiPattern.ReplaceAllString(s, "") }

func TestJUnitMapsTheRunHonestly(t *testing.T) {
	t.Parallel()

	res := results(
		api.Finding{RouteID: "shop/web/h/", TestCaseID: "tc1", Severity: api.SeverityCritical, Aspect: api.AspectStatus, Baseline: "301", Candidate: "200", Hint: "add a redirect filter"},
		api.Finding{RouteID: "shop/web/h/", Severity: api.SeverityCritical, Aspect: api.AspectRoute, Baseline: "Ingress shop/web", Candidate: "no HTTPRoute"},
		api.Finding{RouteID: "shop/web/h/", TestCaseID: "tc1", Severity: api.SeverityInfo, Aspect: api.AspectBody, Baseline: "changes between identical requests", Candidate: "not compared"},
	)
	res.Observations = map[string][]api.Observation{"tc1": {{LatencyMS: 120}, {LatencyMS: 340}}}

	var out strings.Builder
	if err := JUnit(&out, res); err != nil {
		t.Fatal(err)
	}
	body := out.String()

	var report junitReport
	if err := xml.Unmarshal([]byte(body), &report); err != nil {
		t.Fatalf("output is not valid xml: %v\n%s", err, body)
	}

	if report.Failures != 2 {
		t.Errorf("failures = %d, want 2: the critical status and the missing route", report.Failures)
	}
	// Something swapsafe could not check is a skip, never a pass.
	if report.Skipped != 1 {
		t.Errorf("skipped = %d, want 1 for the body it could not compare", report.Skipped)
	}
	if len(report.Suites) != 1 || report.Suites[0].Name != "shop/web/h/" {
		t.Fatalf("suites = %+v, want one named after the route", report.Suites)
	}
	// Every finding is its own case, so no viewer can show one and drop the
	// rest, and the totals add up.
	if report.Failures+report.Skipped > report.Tests {
		t.Errorf("tests = %d but failures + skipped = %d", report.Tests, report.Failures+report.Skipped)
	}
	for _, c := range report.Suites[0].Cases {
		if len(c.Failures)+len(c.Skipped) > 1 {
			t.Errorf("case %q carries %d results; a viewer would show only the first", c.Name, len(c.Failures)+len(c.Skipped))
		}
	}
	if !strings.Contains(body, `time="0.340"`) {
		t.Errorf("the slower endpoint's latency is missing:\n%s", body)
	}
	if !strings.Contains(body, "add a redirect filter") {
		t.Error("the hint did not make it into the failure body")
	}
}

// A probe that matched is a passing test: forty green cases is the part of a
// clean run worth seeing.
func TestJUnitReportsProbesThatMatched(t *testing.T) {
	t.Parallel()

	var out strings.Builder
	if err := JUnit(&out, results()); err != nil {
		t.Fatal(err)
	}

	var report junitReport
	if err := xml.Unmarshal([]byte(out.String()), &report); err != nil {
		t.Fatal(err)
	}
	if report.Tests != 1 || report.Failures != 0 {
		t.Errorf("a clean run gave tests=%d failures=%d, want 1 and 0", report.Tests, report.Failures)
	}
}

func TestSARIF(t *testing.T) {
	t.Parallel()

	res := results(
		api.Finding{RouteID: "shop/web/h/", TestCaseID: "tc1", Severity: api.SeverityCritical, Aspect: api.AspectStatus, Baseline: "301", Candidate: "200", Hint: "add a redirect filter"},
		api.Finding{RouteID: "shop/web/h/", Severity: api.SeverityInfo, Aspect: api.AspectAnnotation, Baseline: "x", Candidate: "not verified"},
	)
	res.TestCases[0].RuleID = "nginx.ssl-redirect"

	var out strings.Builder
	if err := SARIF(&out, res, Options{SourceFile: "manifests/shop.yaml"}); err != nil {
		t.Fatal(err)
	}

	var log sarifLog
	if err := json.Unmarshal([]byte(out.String()), &log); err != nil {
		t.Fatalf("output is not valid json: %v\n%s", err, out.String())
	}

	if log.Version != sarifVersion || log.Schema == "" {
		t.Errorf("schema fields missing: %+v", log)
	}
	if len(log.Runs) != 1 || len(log.Runs[0].Results) != 2 {
		t.Fatalf("got %d results, want 2", len(log.Runs[0].Results))
	}

	first := log.Runs[0].Results[0]
	if first.RuleID != "nginx.ssl-redirect" {
		t.Errorf("ruleId = %q, want the rule that asked the question", first.RuleID)
	}
	if first.Level != "error" {
		t.Errorf("level = %q, want error for a critical finding", first.Level)
	}
	if got := first.Locations[0].PhysicalLocation.ArtifactLocation.URI; got != "manifests/shop.yaml" {
		t.Errorf("uri = %q, want the manifest the objects came from", got)
	}
	if !strings.Contains(first.Message.Text, "add a redirect filter") {
		t.Error("the hint is missing from the message a reviewer sees")
	}

	// An annotation finding has no request behind it and gets its own rule.
	if log.Runs[0].Results[1].RuleID != "swapsafe.annotation" {
		t.Errorf("ruleId = %q, want swapsafe.annotation", log.Runs[0].Results[1].RuleID)
	}
	if log.Runs[0].Results[1].Level != "note" {
		t.Errorf("level = %q, want note for info", log.Runs[0].Results[1].Level)
	}

	// Every rule referenced by a result must be declared.
	declared := map[string]bool{}
	for _, r := range log.Runs[0].Tool.Driver.Rules {
		declared[r.ID] = true
	}
	for _, r := range log.Runs[0].Results {
		if !declared[r.RuleID] {
			t.Errorf("result references rule %q, which the driver does not declare", r.RuleID)
		}
	}
}

// The fingerprint is what stops Code Scanning calling yesterday's finding new
// today, so it must not move when the observed values do.
func TestSARIFFingerprintIgnoresTheValues(t *testing.T) {
	t.Parallel()

	base := api.Finding{RouteID: "r1", TestCaseID: "tc1", Aspect: api.AspectStatus, Baseline: "301", Candidate: "200"}
	moved := base
	moved.Baseline, moved.Candidate = "308", "404"

	if fingerprint(base) != fingerprint(moved) {
		t.Error("the fingerprint changed when only the observed values did")
	}

	elsewhere := base
	elsewhere.Aspect = api.AspectBody
	if fingerprint(base) == fingerprint(elsewhere) {
		t.Error("two different aspects share a fingerprint")
	}
}

func TestSARIFWithoutASourceFile(t *testing.T) {
	t.Parallel()

	var out strings.Builder
	err := SARIF(&out, results(api.Finding{RouteID: "r1", Severity: api.SeverityMajor, Aspect: api.AspectRoute}), Options{})
	if err != nil {
		t.Fatal(err)
	}

	var log sarifLog
	if err := json.Unmarshal([]byte(out.String()), &log); err != nil {
		t.Fatal(err)
	}
	if got := log.Runs[0].Results[0].Locations[0].PhysicalLocation.ArtifactLocation.URI; got == "" {
		t.Error("a result with no manifest still needs somewhere to point")
	}
}
