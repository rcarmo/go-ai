// Command schema-conformance-audit compares go-ai's public JSON Schema API
// with the unchanged upstream v1.7.0 JSON-Schema-Test-Suite corpus.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	goai "github.com/rcarmo/go-ai"
)

const (
	pinnedCommit       = "fb0fe823539f6d04850f6e34748c01f01f212e1f"
	testedRuntimeBase  = "f34627d6fea857d649c3966d58f8c556a76c1dc1"
	pinnedSuiteSHA256  = "cc4e4efb31118f4a0c8cf1cf358edc97bd0a0cc70d083d8a0a952414fd120eec"
	resolvedCrossDraft = "draft7/optional/cross-draft > refs to future drafts are processed as future drafts > missing bar is invalid"
)

var expectedDispositions = map[string]disposition{
	"draft2020-12/vocabulary > schema that uses custom metaschema with with no validation vocabulary > no validation: invalid number, but it still validates": {
		Kind: "inherited_upstream_expected_failure", Official: true, Upstream: false, Go: false,
	},
	"draft2020-12/optional/format-assertion > schema that uses custom metaschema with format-assertion: false > format-assertion: false: invalid string": {
		Kind: "inherited_upstream_expected_failure", Official: false, Upstream: true, Go: true,
	},
	"draft2020-12/optional/format-assertion > schema that uses custom metaschema with format-assertion: true > format-assertion: true: invalid string": {
		Kind: "inherited_upstream_expected_failure", Official: false, Upstream: true, Go: true,
	},
	"draft2020-12/optional/cross-draft > refs to historic drafts are processed as historic drafts > first item not a string is valid": {
		Kind: "inherited_upstream_expected_failure", Official: true, Upstream: false, Go: false,
	},
	resolvedCrossDraft: {
		Kind: "resolved_upstream_expected_failure", Official: false, Upstream: true, Go: false,
	},
	"draft7/optional/content > validation of string-encoded content based on media type > an invalid JSON document": {
		Kind: "inherited_upstream_expected_failure", Official: false, Upstream: true, Go: true,
	},
	"draft7/optional/content > validation of binary string-encoding > an invalid base64 string (% is not a valid character)": {
		Kind: "inherited_upstream_expected_failure", Official: false, Upstream: true, Go: true,
	},
	"draft7/optional/content > validation of binary-encoded media type documents > a validly-encoded invalid JSON document": {
		Kind: "inherited_upstream_expected_failure", Official: false, Upstream: true, Go: true,
	},
	"draft7/optional/content > validation of binary-encoded media type documents > an invalid base64 string that is valid JSON": {
		Kind: "inherited_upstream_expected_failure", Official: false, Upstream: true, Go: true,
	},
}

type suiteGroup struct {
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"schema"`
	Tests       []struct {
		Description string          `json:"description"`
		Data        json.RawMessage `json:"data"`
		Valid       bool            `json:"valid"`
	} `json:"tests"`
}

type suiteFile struct {
	Name   string
	Draft  goai.JSONSchemaReferenceDraft
	Groups []suiteGroup
}

type unexpected struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Official bool   `json:"official_valid"`
	Upstream bool   `json:"upstream_valid"`
	Go       bool   `json:"go_valid"`
	Detail   string `json:"detail,omitempty"`
}

type disposition struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Official bool   `json:"official_valid"`
	Upstream bool   `json:"upstream_valid"`
	Go       bool   `json:"go_valid"`
}

type report struct {
	Pin                         string         `json:"pin"`
	TestedRuntimeBase           string         `json:"tested_runtime_base"`
	Root                        string         `json:"root"`
	SuiteSHA256                 string         `json:"suite_sha256"`
	InputFiles                  int            `json:"input_files"`
	Files                       int            `json:"files"`
	Resources                   int            `json:"resources"`
	Vectors                     int            `json:"vectors"`
	KnownFailures               int            `json:"known_failures"`
	PassedUpstream              int            `json:"passed_upstream_behavior"`
	PassedOfficial              int            `json:"passed_official_expectation"`
	PassedErrorAgreement        int            `json:"passed_error_agreement"`
	KnownFailureParity          int            `json:"known_failure_parity"`
	InheritedExpectedFailures   int            `json:"inherited_expected_failures"`
	ResolvedUpstreamXFailures   int            `json:"resolved_upstream_expected_failures"`
	UnexpectedByKind            map[string]int `json:"unexpected_by_kind"`
	Unexpected                  []unexpected   `json:"unexpected"`
	ExpectedFailureDispositions []disposition  `json:"expected_failure_dispositions"`
}

func main() {
	root := flag.String("root", "", "unchanged pinned pi checkout root")
	out := flag.String("out", "", "JSON report path (stdout if empty)")
	flag.Parse()
	if *root == "" {
		fatalf("-root is required")
	}
	paths, digest, err := usedInputPaths(*root)
	if err != nil {
		fatalf("digest inputs: %v", err)
	}
	if err := verifyPinnedInputs(*root, paths); err != nil {
		fatalf("verify pinned inputs: %v", err)
	}
	files, err := loadSuite(*root)
	if err != nil {
		fatalf("load suite: %v", err)
	}
	resources, err := loadResources(*root)
	if err != nil {
		fatalf("load resources: %v", err)
	}
	if err := verifyPinnedDigest(digest); err != nil {
		fatalf("verify fixture digest: %v", err)
	}
	r := report{
		Pin: pinnedCommit, TestedRuntimeBase: testedRuntimeBase, Root: *root, SuiteSHA256: digest, InputFiles: len(paths),
		Files: len(files), Resources: len(resources), UnexpectedByKind: map[string]int{},
		Unexpected: []unexpected{}, ExpectedFailureDispositions: []disposition{},
	}
	for _, file := range files {
		assertFormats := strings.Contains(file.Name, "/optional/format/")
		for _, group := range file.Groups {
			for _, test := range group.Tests {
				r.Vectors++
				id := file.Name + " > " + group.Description + " > " + test.Description
				_, known := expectedDispositions[id]
				upstream := test.Valid
				if known {
					r.KnownFailures++
					upstream = !upstream
				}
				options := goai.JSONSchemaCompileOptions{JSONSchemaCheckOptions: goai.JSONSchemaCheckOptions{
					Resources: resources, Draft: file.Draft, AssertFormats: assertFormats,
				}}
				compiled, err := goai.CompileJSONSchema(group.Schema, options)
				if err != nil {
					r.unexpected(id, "compile_error", test.Valid, upstream, false, err.Error())
					continue
				}
				got, err := compiled.Check(test.Data)
				if err != nil {
					r.unexpected(id, "check_error", test.Valid, upstream, false, err.Error())
					continue
				}
				if got == upstream {
					r.PassedUpstream++
				}
				if got == test.Valid {
					r.PassedOfficial++
				}
				if known {
					switch {
					case got == upstream:
						r.KnownFailureParity++
						r.InheritedExpectedFailures++
						r.ExpectedFailureDispositions = append(r.ExpectedFailureDispositions, disposition{
							ID: id, Kind: "inherited_upstream_expected_failure", Official: test.Valid, Upstream: upstream, Go: got,
						})
					case got == test.Valid:
						r.ResolvedUpstreamXFailures++
						r.ExpectedFailureDispositions = append(r.ExpectedFailureDispositions, disposition{
							ID: id, Kind: "resolved_upstream_expected_failure", Official: test.Valid, Upstream: upstream, Go: got,
						})
					}
				} else if got != test.Valid {
					r.unexpected(id, "check_result", test.Valid, upstream, got, "check differs from official and pinned upstream")
				}
				explained, err := compiled.Explain(test.Data)
				if err != nil {
					r.unexpected(id, "explain_error", test.Valid, upstream, got, err.Error())
					continue
				}
				if (len(explained) == 0) != got {
					r.unexpected(id, "error_agreement", test.Valid, upstream, got, fmt.Sprintf("errors=%d", len(explained)))
					continue
				}
				r.PassedErrorAgreement++
			}
		}
	}
	if err := emit(*out, r); err != nil {
		fatalf("write report: %v", err)
	}
	if !r.matchesExpected() {
		fmt.Fprintln(os.Stderr, "unexpected schema conformance result")
		os.Exit(1)
	}
}

func (r *report) unexpected(id, kind string, official, upstream, got bool, detail string) {
	r.UnexpectedByKind[kind]++
	r.Unexpected = append(r.Unexpected, unexpected{
		ID: id, Kind: kind, Official: official, Upstream: upstream, Go: got, Detail: detail,
	})
}

func (r report) matchesExpected() bool {
	if len(r.Unexpected) != 0 || r.Pin != pinnedCommit || r.TestedRuntimeBase != testedRuntimeBase ||
		r.SuiteSHA256 != pinnedSuiteSHA256 || r.InputFiles != 189 || r.Files != 144 ||
		r.Resources != 45 || r.Vectors != 4213 || r.KnownFailures != 9 ||
		r.PassedUpstream != 4212 || r.PassedOfficial != 4205 || r.PassedErrorAgreement != 4213 ||
		r.KnownFailureParity != 8 || r.InheritedExpectedFailures != 8 ||
		r.ResolvedUpstreamXFailures != 1 || len(r.ExpectedFailureDispositions) != 9 {
		return false
	}
	for _, got := range r.ExpectedFailureDispositions {
		want, known := expectedDispositions[got.ID]
		if !known || got.Kind != want.Kind || got.Official != want.Official ||
			got.Upstream != want.Upstream || got.Go != want.Go {
			return false
		}
	}
	seen := make(map[string]bool, len(r.ExpectedFailureDispositions))
	for _, got := range r.ExpectedFailureDispositions {
		if seen[got.ID] {
			return false
		}
		seen[got.ID] = true
	}
	return len(seen) == len(expectedDispositions)
}

func verifyPinnedDigest(got string) error {
	if got != pinnedSuiteSHA256 {
		return fmt.Errorf("computed digest=%s, want %s", got, pinnedSuiteSHA256)
	}
	return nil
}

func loadSuite(root string) ([]suiteFile, error) {
	var files []suiteFile
	for _, spec := range []struct {
		dir   string
		draft goai.JSONSchemaReferenceDraft
	}{{"draft2020-12", goai.JSONSchemaReferenceDraft202012}, {"draft7", goai.JSONSchemaReferenceDraft7}} {
		base := filepath.Join(root, "packages/schema/test/fixtures/json-schema-test-suite/tests", spec.dir)
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".json") {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			var groups []suiteGroup
			if err := json.Unmarshal(data, &groups); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			rel, err := filepath.Rel(filepath.Join(root, "packages/schema/test/fixtures/json-schema-test-suite/tests"), path)
			if err != nil {
				return err
			}
			files = append(files, suiteFile{Name: strings.TrimSuffix(filepath.ToSlash(rel), ".json"), Draft: spec.draft, Groups: groups})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	return files, nil
}

func loadResources(root string) (map[string]json.RawMessage, error) {
	resources := make(map[string]json.RawMessage)
	remotes := filepath.Join(root, "packages/schema/test/fixtures/json-schema-test-suite/remotes")
	err := filepath.WalkDir(remotes, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".json") {
			return nil
		}
		rel, err := filepath.Rel(remotes, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		resources["http://localhost:1234/"+filepath.ToSlash(rel)] = data
		return nil
	})
	if err != nil {
		return nil, err
	}
	meta := filepath.Join(root, "packages/schema/test/fixtures/meta-schemas")
	mapping := map[string]string{
		"http://json-schema.org/draft-07/schema":       "draft-07-schema.json",
		"https://json-schema.org/draft/2020-12/schema": "draft2020-12-schema.json",
	}
	for _, vocabulary := range []string{"core", "applicator", "unevaluated", "validation", "meta-data", "format-annotation", "content"} {
		mapping["https://json-schema.org/draft/2020-12/meta/"+vocabulary] = "draft2020-12-meta-" + vocabulary + ".json"
	}
	for uri, name := range mapping {
		data, err := os.ReadFile(filepath.Join(meta, name))
		if err != nil {
			return nil, err
		}
		resources[uri] = data
	}
	return resources, nil
}

func usedInputPaths(root string) ([]string, string, error) {
	var paths []string
	for _, base := range []string{
		filepath.Join(root, "packages/schema/test/fixtures/json-schema-test-suite"),
		filepath.Join(root, "packages/schema/test/fixtures/meta-schemas"),
	} {
		if err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && strings.HasSuffix(d.Name(), ".json") {
				paths = append(paths, path)
			}
			return nil
		}); err != nil {
			return nil, "", err
		}
	}
	sort.Strings(paths)
	h := sha256.New()
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, "", err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil, "", err
		}
		fmt.Fprintf(h, "%s\x00", filepath.ToSlash(rel))
		h.Write(data)
	}
	return paths, hex.EncodeToString(h.Sum(nil)), nil
}

func verifyPinnedInputs(root string, paths []string) error {
	head, err := gitOutput(root, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if strings.TrimSpace(head) != pinnedCommit {
		return fmt.Errorf("HEAD=%s, want %s", strings.TrimSpace(head), pinnedCommit)
	}
	trackedOut, err := gitOutput(root, "ls-files", "-z", "--",
		"packages/schema/test/fixtures/json-schema-test-suite",
		"packages/schema/test/fixtures/meta-schemas")
	if err != nil {
		return err
	}
	tracked := make(map[string]bool)
	for _, name := range strings.Split(trackedOut, "\x00") {
		if name != "" {
			tracked[name] = true
		}
	}
	for _, path := range paths {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if !tracked[filepath.ToSlash(rel)] {
			return fmt.Errorf("input is not tracked at pin: %s", rel)
		}
	}
	status, err := gitOutput(root, "status", "--porcelain", "--untracked-files=no", "--",
		"packages/schema/test/fixtures/json-schema-test-suite",
		"packages/schema/test/fixtures/meta-schemas")
	if err != nil {
		return err
	}
	if strings.TrimSpace(status) != "" {
		return fmt.Errorf("fixture inputs differ from pin:\n%s", status)
	}
	return nil
}

func gitOutput(root string, args ...string) (string, error) {
	cmdArgs := append([]string{"-C", root}, args...)
	output, err := exec.Command("git", cmdArgs...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, output)
	}
	return string(output), nil
}

func emit(path string, r report) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if path == "" {
		_, err = os.Stdout.Write(data)
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(2)
}
