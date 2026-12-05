package report

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"

	api "github.com/tuan-nguyenduc/swapsafe/pkg/api/v1alpha1"
)

// sarifVersion and sarifSchema are what GitHub Code Scanning expects.
const (
	sarifVersion = "2.1.0"
	sarifSchema  = "https://json.schemastore.org/sarif-2.1.0.json"
	toolURI      = "https://github.com/tuan-nguyenduc/swapsafe"
)

// SARIF writes the findings in the format GitHub Code Scanning reads, so a
// difference shows up as an annotation on the manifest that caused it rather
// than as a line buried in a job log.
//
// Every finding needs somewhere to point. swapsafe's findings are about
// Kubernetes objects, and the file those objects came from is the closest
// thing to a place in the repository — so results land on the manifest, and
// on its first line, because nothing here tracks line numbers.
func SARIF(w io.Writer, res api.Results, opts Options) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(buildSARIF(res, opts)); err != nil {
		return fmt.Errorf("writing sarif: %w", err)
	}
	return nil
}

type sarifLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool    sarifTool     `json:"tool"`
	Results []sarifResult `json:"results"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name           string      `json:"name"`
	InformationURI string      `json:"informationUri"`
	Version        string      `json:"version,omitempty"`
	Rules          []sarifRule `json:"rules"`
}

type sarifRule struct {
	ID               string         `json:"id"`
	Name             string         `json:"name"`
	ShortDescription sarifText      `json:"shortDescription"`
	Help             sarifText      `json:"help,omitempty"`
	Properties       sarifRuleProps `json:"properties,omitempty"`
}

type sarifRuleProps struct {
	Tags []string `json:"tags,omitempty"`
}

type sarifText struct {
	Text string `json:"text"`
}

type sarifResult struct {
	RuleID              string            `json:"ruleId"`
	Level               string            `json:"level"`
	Message             sarifText         `json:"message"`
	Locations           []sarifLocation   `json:"locations"`
	PartialFingerprints map[string]string `json:"partialFingerprints"`
}

type sarifLocation struct {
	PhysicalLocation sarifPhysical `json:"physicalLocation"`
}

type sarifPhysical struct {
	ArtifactLocation sarifArtifact `json:"artifactLocation"`
	Region           sarifRegion   `json:"region"`
}

type sarifArtifact struct {
	URI string `json:"uri"`
}

type sarifRegion struct {
	StartLine int `json:"startLine"`
}

func buildSARIF(res api.Results, opts Options) sarifLog {
	rules := map[string]api.TestCase{}
	for _, tc := range res.TestCases {
		rules[tc.ID] = tc
	}

	location := opts.SourceFile
	if location == "" {
		// Read from a cluster, so there is no file. Code Scanning needs an
		// artifact all the same; name the tool rather than invent a path.
		location = "swapsafe"
	}

	run := sarifRun{
		Tool: sarifTool{Driver: sarifDriver{
			Name:           "swapsafe",
			InformationURI: toolURI,
			Version:        res.Metadata.Version,
		}},
		Results: []sarifResult{},
	}

	seen := map[string]bool{}
	for _, f := range res.Findings {
		ruleID := sarifRuleID(f, rules)
		if !seen[ruleID] {
			seen[ruleID] = true
			run.Tool.Driver.Rules = append(run.Tool.Driver.Rules, sarifRule{
				ID:               ruleID,
				Name:             ruleID,
				ShortDescription: sarifText{Text: ruleDescription(ruleID)},
				Properties:       sarifRuleProps{Tags: []string{"swapsafe", "gateway-api", "migration"}},
			})
		}

		run.Results = append(run.Results, sarifResult{
			RuleID:  ruleID,
			Level:   sarifLevel(f.Severity),
			Message: sarifText{Text: sarifMessage(f, rules)},
			Locations: []sarifLocation{{
				PhysicalLocation: sarifPhysical{
					ArtifactLocation: sarifArtifact{URI: location},
					Region:           sarifRegion{StartLine: 1},
				},
			}},
			PartialFingerprints: map[string]string{"swapsafe/v1": fingerprint(f)},
		})
	}

	slices.SortFunc(run.Tool.Driver.Rules, func(a, b sarifRule) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})

	return sarifLog{Schema: sarifSchema, Version: sarifVersion, Runs: []sarifRun{run}}
}

// sarifRuleID groups findings the way a reader thinks about them: by the
// swapsafe rule that asked the question. Findings with no request behind them
// get a rule of their own rather than being lumped under the baseline.
func sarifRuleID(f api.Finding, cases map[string]api.TestCase) string {
	if tc, ok := cases[f.TestCaseID]; ok && tc.RuleID != "" {
		return tc.RuleID
	}
	switch f.Aspect {
	case api.AspectRoute:
		return "swapsafe.route"
	case api.AspectAnnotation:
		return "swapsafe.annotation"
	default:
		return "swapsafe.difference"
	}
}

func ruleDescription(ruleID string) string {
	switch ruleID {
	case "swapsafe.route":
		return "An Ingress route with no HTTPRoute carrying its traffic"
	case "swapsafe.annotation":
		return "An ingress-nginx annotation swapsafe did not verify"
	case "swapsafe.difference":
		return "A difference between the two endpoints"
	default:
		return "Behaviour covered by the " + ruleID + " rule"
	}
}

// sarifLevel maps severity onto what Code Scanning understands. minor becomes
// a warning rather than a note: it is still a difference someone chose to
// accept, not an observation.
func sarifLevel(s api.Severity) string {
	switch s {
	case api.SeverityCritical, api.SeverityMajor:
		return "error"
	case api.SeverityMinor:
		return "warning"
	default:
		return "note"
	}
}

func sarifMessage(f api.Finding, cases map[string]api.TestCase) string {
	msg := f.RouteID + " — " + describeFinding(f)
	if tc, ok := cases[f.TestCaseID]; ok {
		msg += " (" + describeRequest(tc.Request) + ")"
	}
	if f.Hint != "" {
		msg += "\n\n" + f.Hint
	}
	return msg
}

// fingerprint lets Code Scanning recognize the same finding across runs, so a
// difference that was there yesterday is not reported as new today. It
// deliberately leaves out the observed values, which change.
func fingerprint(f api.Finding) string {
	sum := sha256.Sum256([]byte(f.RouteID + "\x00" + f.TestCaseID + "\x00" + f.Aspect))
	return hex.EncodeToString(sum[:8])
}
