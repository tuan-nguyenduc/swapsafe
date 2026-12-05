package report

import (
	"encoding/xml"
	"fmt"
	"io"
	"strconv"

	api "github.com/tuan-nguyenduc/swapsafe/pkg/api/v1alpha1"
)

// JUnit writes the run as a JUnit report, which is what most CI systems
// already know how to display.
//
// The mapping is the honest one: a route is a suite, a probe is a test case,
// a difference is a failure, and something swapsafe could not verify is a
// skip rather than a pass. A probe that matched shows up as a passing test,
// because "these forty requests answered identically" is the part of the run
// worth seeing when nothing is wrong.
func JUnit(w io.Writer, res api.Results) error {
	report := buildJUnit(res)

	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(report); err != nil {
		return fmt.Errorf("writing junit: %w", err)
	}
	_, err := io.WriteString(w, "\n")
	return err
}

type junitReport struct {
	XMLName  xml.Name     `xml:"testsuites"`
	Name     string       `xml:"name,attr"`
	Tests    int          `xml:"tests,attr"`
	Failures int          `xml:"failures,attr"`
	Skipped  int          `xml:"skipped,attr"`
	Suites   []junitSuite `xml:"testsuite"`
}

type junitSuite struct {
	Name     string      `xml:"name,attr"`
	Tests    int         `xml:"tests,attr"`
	Failures int         `xml:"failures,attr"`
	Skipped  int         `xml:"skipped,attr"`
	Cases    []junitCase `xml:"testcase"`
}

type junitCase struct {
	Name      string         `xml:"name,attr"`
	Classname string         `xml:"classname,attr"`
	Time      string         `xml:"time,attr,omitempty"`
	Failures  []junitFailure `xml:"failure,omitempty"`
	Skipped   []junitSkipped `xml:"skipped,omitempty"`
}

type junitFailure struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Text    string `xml:",chardata"`
}

type junitSkipped struct {
	Message string `xml:"message,attr"`
}

func buildJUnit(res api.Results) junitReport {
	findings := findingsByTestCase(res)
	report := junitReport{Name: "swapsafe"}

	for _, route := range res.Routes {
		suite := junitSuite{Name: route.ID}

		// Findings about the route itself, which no request produced.
		for _, f := range findings[routeKey(route.ID)] {
			suite.Cases = append(suite.Cases, caseFor(route.ID, f.Aspect, "", &f))
		}

		for _, tc := range res.TestCases {
			if tc.RouteID != route.ID {
				continue
			}
			name, time := describeRequest(tc.Request), latencyOf(res, tc.ID)

			found := findings[tc.ID]
			if len(found) == 0 {
				// Nothing to report, which is a passing test: "these forty
				// requests answered identically" is what a clean run says.
				suite.Cases = append(suite.Cases, caseFor(route.ID, name, time, nil))
				continue
			}
			// One case per finding rather than one case carrying several.
			// Plenty of CI viewers show only the first failure of a test, and
			// a report that hides findings is worse than no report.
			for _, f := range found {
				suite.Cases = append(suite.Cases, caseFor(route.ID, name+" — "+f.Aspect, time, &f))
			}
		}

		for _, c := range suite.Cases {
			suite.Tests++
			suite.Failures += len(c.Failures)
			suite.Skipped += len(c.Skipped)
		}
		report.Suites = append(report.Suites, suite)
		report.Tests += suite.Tests
		report.Failures += suite.Failures
		report.Skipped += suite.Skipped
	}
	return report
}

// caseFor turns one probe into a test case. A difference that matters is a
// failure, one swapsafe could not check is a skip, and no finding at all is
// a pass.
func caseFor(routeID, name, time string, f *api.Finding) junitCase {
	c := junitCase{Name: name, Classname: routeID, Time: time}
	switch {
	case f == nil:
	case f.Severity == api.SeverityInfo:
		c.Skipped = append(c.Skipped, junitSkipped{Message: describeFinding(*f)})
	default:
		c.Failures = append(c.Failures, junitFailure{
			Message: describeFinding(*f),
			Type:    string(f.Severity),
			Text:    f.Hint,
		})
	}
	return c
}

func describeFinding(f api.Finding) string {
	return fmt.Sprintf("%s: baseline %s, candidate %s", f.Aspect, f.Baseline, f.Candidate)
}

// routeKey names the bucket for findings that belong to a route rather than
// to any one request. It cannot collide with a test case ID, which is a hash.
func routeKey(routeID string) string { return "route:" + routeID }

func findingsByTestCase(res api.Results) map[string][]api.Finding {
	out := make(map[string][]api.Finding, len(res.Findings))
	for _, f := range res.Findings {
		key := f.TestCaseID
		if key == "" {
			key = routeKey(f.RouteID)
		}
		out[key] = append(out[key], f)
	}
	return out
}

// latencyOf reports how long the slower of the two endpoints took, in
// seconds, which is what a JUnit viewer shows next to the test.
func latencyOf(res api.Results, testCaseID string) string {
	var slowest int64
	for _, o := range res.Observations[testCaseID] {
		slowest = max(slowest, o.LatencyMS)
	}
	if slowest == 0 {
		return ""
	}
	return strconv.FormatFloat(float64(slowest)/1000, 'f', 3, 64)
}
