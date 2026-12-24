// brew.go holds the brew code.

package repackage

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"io"
	neturl "net/url"
	"regexp"
	"sort"
	"strings"
	"text/template"

	"github.com/wow-look-at-my/buildhost/internal/db"
)

var brewUnsafeChars = regexp.MustCompile(`[^a-zA-Z0-9 .,;:!?@&()/'+*=_-]`)

func sanitizeBrewString(s string) string {
	return brewUnsafeChars.ReplaceAllString(s, "")
}

func init() { Register(&Brew{}) }

type Brew struct{}

func (b *Brew) Format() Format { return FormatBrew }

func (b *Brew) Applicable(a db.Artifact) bool {
	if a.Kind == db.KindAssets || a.Kind.ServedViaDockerOnly() {
		return false
	}
	return a.OS == db.OSLinux || a.OS == db.OSDarwin
}

// brewTemplate always emits a TOP-LEVEL url/sha256 (the canonical resource,

var brewTemplate = template.Must(template.New("formula").Parse(`{{ .DownloadStrategy }}
{{ if .Private }}{{ .PrivateStrategy }}
{{ end }}class {{ .ClassName }} < Formula
  desc "{{ .Description }}"
  homepage "{{ .Homepage }}"
  version "{{ .Version }}"
  license "{{ .License }}"

  # brew extract and brew version-install rename the class to <name>AT<version>.
  # A renamed class pins one release, so it must not link over the latest one.
  keg_only "it pins one release, and the unversioned formula links the same command" if name.to_s.split("::").last != "{{ .BaseClassName }}"

  url "{{ .Canonical.URL }}", using: {{ .Strategy }}
  sha256 "{{ .Canonical.SHA256 }}"
  {{- if .DependsOnOS }}
  depends_on :{{ .DependsOnOS }}
  {{- end }}
  {{- range .Depends }}
  depends_on "{{ . }}"
  {{- end }}

  {{- range .Resources }}
  on_{{ .OS }} do
    on_{{ .Arch }} do
      url "{{ .URL }}", using: {{ $.Strategy }}
      sha256 "{{ .SHA256 }}"
    end
  end
  {{- end }}
  {{- if eq .Kind "binary" }}

  # Homebrew's Cleaner rewrites the mode of everything under bin: 0555 for a
  # file it recognizes as executable (shebang script, ELF, Mach-O), 0444 for
  # anything else. An Actually Portable Executable is none of those, and it
  # rewrites itself in place on first run, so it needs both bits the Cleaner
  # would take away. skip_clean keeps the 0755 installed below.
  skip_clean "bin"
  {{- end }}

  def install
    {{- if eq .Kind "binary" }}
    bin.install "{{ .InstallName }}"
    chmod 0755, bin/"{{ .InstallName }}"
    {{- else if eq .Kind "library" }}
    lib.install "{{ .InstallName }}"
    {{- else }}
    prefix.install Dir["*"]
    {{- end }}
  end
  {{- if .Service }}

  service do
    run [opt_bin/"{{ .InstallName }}"{{ range .ServiceArgs }}, {{ . }}{{ end }}]
    keep_alive successful_exit: false
    log_path var/"log/{{ .InstallName }}.log"
    error_log_path var/"log/{{ .InstallName }}.log"
    process_type :interactive
  end
  {{- end }}
end
`))

// brewInstallName returns the path the staged download exposes for install.
func brewInstallName(project string) string {
	if i := strings.LastIndexByte(project, '/'); i >= 0 {
		return project[i+1:]
	}
	return project
}

// BrewDownloadStrategy is the Ruby download strategy every formula carries
// inline. It makes curl ask for a compressed transfer and decode it.
//
//go:embed brew-download-strategy.rb
var BrewDownloadStrategy string

// BrewPrivateStrategy is the Ruby download strategy every private formula
// carries inline. An extracted formula lands in another tap, so it cannot
// require a file from this.
//
//go:embed brew-private-strategy.rb
var BrewPrivateStrategy string

type brewData struct {
	DownloadStrategy string
	// Strategy is the class each url downloads with.
	Strategy        string
	ClassName       string
	Name            string
	InstallName     string
	Description     string
	Homepage        string
	Version         string
	License         string
	Kind            string
	Private         bool
	PrivateStrategy string
	// BaseClassName is the unversioned class name, which the keg_only check compares against.
	BaseClassName string
	Service       bool
	// ServiceArgs holds each service argument as a Ruby string literal.
	ServiceArgs []string
	Canonical   BrewResource
	DependsOnOS string
	Depends     []string
	Resources   []BrewResource
}

// BrewTap is the tap name every install command adds the generated tap under.
const BrewTap = "pazer/build"

// BrewDownloadCoding is the transfer coding a formula URL names.
const BrewDownloadCoding = "zstd"

// BrewDependency is the tap-qualified name a formula depends on another formula by.
func BrewDependency(formula string) string {
	return BrewTap + "/" + formula
}

// brewCanonicalResource picks the deterministic resource emitted as the
// formula's top-level url/sha256: linux/intel when present (the org's default
func brewCanonicalResource(resources []BrewResource) BrewResource {
	sorted := make([]BrewResource, len(resources))
	copy(sorted, resources)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].OS != sorted[j].OS {
			return sorted[i].OS < sorted[j].OS
		}
		return sorted[i].Arch < sorted[j].Arch
	})
	for _, r := range sorted {
		if r.OS == "linux" && r.Arch == "intel" {
			return r
		}
	}
	return sorted[0]
}

func brewDependsOnOS(resources []BrewResource) string {
	osName := ""
	for _, r := range resources {
		if osName != "" && r.OS != osName {
			return ""
		}
		osName = r.OS
	}
	return osName
}

type BrewResource struct {
	OS     string
	Arch   string
	URL    string
	SHA256 string
}

type BrewFormula struct {
	ClassName string
	Name      string
	// Formula is the tap name, when it is not the folded Name.
	Formula     string
	Description string
	Homepage    string
	Version     string
	License     string
	Kind        string
	// Private marks a formula for a private project: it carries BrewPrivateStrategy.
	Private bool
	// Versioned marks a name@version formula, whose class Homebrew renames to <name>AT<version>.
	Versioned bool
	// Service adds a `service do` block so `brew services start` manages.
	Service bool
	// ServiceArgs are the arguments the service block passes to the binary.
	ServiceArgs []string
	// Depends lists the tap formula names of the formulas this depends on.
	Depends   []string
	Resources []BrewResource
}

// rubyStringLiteral writes s as a double-quoted Ruby string with no interpolation.
// The caller refuses control characters.
func rubyStringLiteral(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `#`, `\#`)
	return `"` + r.Replace(s) + `"`
}

func RenderBrewFormula(f BrewFormula) (*Output, error) {
	if len(f.Resources) == 0 {
		return nil, fmt.Errorf("formula %q has no resources", f.Name)
	}
	formula := f.Formula
	if formula == "" {
		formula = BrewFormulaName(f.Name)
	}
	strategy := "CompressedCurlDownloadStrategy"
	if f.Private {
		strategy = "BuildhostCurlDownloadStrategy"
	}
	d := brewData{
		DownloadStrategy: BrewDownloadStrategy,
		Strategy:         strategy,
		ClassName:        f.ClassName,
		Name:             sanitizeBrewString(f.Name),
		InstallName:      sanitizeBrewString(brewInstallName(f.Name)),
		Description:      sanitizeBrewString(f.Description),
		Homepage:         sanitizeBrewString(f.Homepage),
		Version:          sanitizeBrewString(f.Version),
		License:          sanitizeBrewString(f.License),
		Kind:             f.Kind,
		Private:          f.Private,
		PrivateStrategy:  BrewPrivateStrategy,
		BaseClassName:    BrewClassName(formula),
		// The service block references opt_bin/<InstallName>, which exists
		Service:     f.Service && f.Kind == "binary",
		Canonical:   brewCanonicalResource(f.Resources),
		DependsOnOS: brewDependsOnOS(f.Resources),
		Resources:   f.Resources,
	}
	for _, dep := range f.Depends {
		d.Depends = append(d.Depends, sanitizeBrewString(BrewDependency(dep)))
	}
	if d.Service {
		if err := db.ValidateServiceArgs(f.ServiceArgs); err != nil {
			return nil, fmt.Errorf("formula %q: %w", f.Name, err)
		}
		for _, arg := range f.ServiceArgs {
			d.ServiceArgs = append(d.ServiceArgs, rubyStringLiteral(arg))
		}
	}

	var buf bytes.Buffer
	if err := brewTemplate.Execute(&buf, d); err != nil {
		return nil, fmt.Errorf("execute template: %w", err)
	}

	filename := f.Name + ".rb"
	return &Output{
		Reader:   io.NopCloser(&buf),
		Filename: filename,
		Size:     int64(buf.Len()),
	}, nil
}

func (b *Brew) Repackage(_ context.Context, input Input) (*Output, error) {
	if !BrewEligibleProjectName(input.Project.Name) {
		return nil, fmt.Errorf("project name %q cannot be a Homebrew formula (Ruby class names cannot start with a digit)", input.Project.Name)
	}
	h := sha256.New()
	if _, err := io.Copy(h, input.Reader); err != nil {
		return nil, fmt.Errorf("hash artifact: %w", err)
	}
	sha := fmt.Sprintf("%x", h.Sum(nil))

	version := strings.TrimPrefix(input.Release.Version, "v")
	if version == "" {
		version = fmt.Sprintf("%d", input.Release.VersionNum)
	}

	brewOS := "macos"
	if input.Artifact.OS == db.OSLinux {
		brewOS = "linux"
	}
	brewArch := "arm"
	if input.Artifact.Arch == db.ArchAMD64 {
		brewArch = "intel"
	}

	var url string
	if input.DownloadURL != nil {
		url = input.DownloadURL(input.Project.Name, version, input.Artifact.OS, input.Artifact.Arch, PayloadFormat)
	} else {
		dlBase := dlServiceURL(input.BaseURL)
		q := neturl.Values{"os": {string(input.Artifact.OS)}, "arch": {string(input.Artifact.Arch)}}
		if version != "" {
			q.Set("v", "v"+version)
		}
		q.Set("fmt", PayloadFormat)
		q.Set("coding", BrewDownloadCoding)
		url = dlBase + "/" + input.Project.Name + "?" + q.Encode()
	}

	return RenderBrewFormula(BrewFormula{
		ClassName:   BrewClassName(input.Project.Name),
		Name:        sanitizeBrewString(input.Project.Name),
		Description: sanitizeBrewString(firstNonEmpty(input.Project.Description, input.Project.Name)),
		Homepage:    sanitizeBrewString(firstNonEmpty(input.Project.Homepage, input.BaseURL)),
		Version:     sanitizeBrewString(version),
		License:     sanitizeBrewString(firstNonEmpty(input.Project.License, "MIT")),
		Kind:        string(input.Artifact.Kind),
		Private:     input.Project.IsPrivate,
		Service:     input.Project.CreateService,
		ServiceArgs: input.Project.ServiceArgs,
		Depends:     brewDependsOf(input.Project),
		Resources: []BrewResource{{
			OS:     brewOS,
			Arch:   brewArch,
			URL:    url,
			SHA256: sha,
		}},
	})
}

// brewDependsOf names the formula of each project p depends on by its folded name.
func brewDependsOf(p db.Project) []string {
	var names []string
	for _, dep := range p.DependsOn() {
		names = append(names, BrewFormulaName(dep))
	}
	return names
}

// BrewClassName derives the formula's Ruby class name from the project name. It MUST match what Homebrew derives from the formula FILENAME (Formulary.class_s of the folded name). Otherwise, the tap's formulas fail to load with "expected to find
// class" -- and it must always be a valid Ruby
func BrewClassName(name string) string {
	parts := strings.FieldsFunc(name, func(r rune) bool {
		return r == '-' || r == '_' || r == '/' || r == '.'
	})
	var b strings.Builder
	for _, p := range parts {
		if len(p) > 0 {
			b.WriteString(strings.ToUpper(p[:1]))
			b.WriteString(p[1:])
		}
	}
	return b.String()
}

func BrewEligibleProjectName(name string) bool {
	return name != "" && name[0] >= 'a' && name[0] <= 'z'
}

// BrewFormulaName is the tap filename stem, and therefore the name a user
func BrewFormulaName(project string) string {
	return strings.ReplaceAll(project, "/", "-")
}

// BrewFormulaPath is the tap path of a project's unversioned formula.
func BrewFormulaPath(project string) string {
	return "Formula/" + BrewFormulaName(project) + ".rb"
}

// BrewVersionedFormulaName is the name a user types to install one release:
// "<formula>@<version>".
func BrewVersionedFormulaName(project, version string) string {
	return BrewFormulaName(project) + "@" + version
}

var brewVersionChars = regexp.MustCompile(`^[0-9][0-9A-Za-z.+_-]*$`)

var brewClassConstant = regexp.MustCompile(`^[A-Z][A-Za-z0-9_]*$`)

// BrewVersionedClassName returns the class Homebrew expects in the versioned
// formula file, and false when that class cannot be a Ruby constant. A
// version must start with a digit: Homebrew turns "@<digit>" into "AT", and
// any other "@" stays in the class name.
func BrewVersionedClassName(project, version string) (string, bool) {
	if !BrewEligibleProjectName(project) || !brewVersionChars.MatchString(version) {
		return "", false
	}
	name := brewClassS(BrewVersionedFormulaName(project, version))
	return name, brewClassConstant.MatchString(name)
}

// brewClassS ports Homebrew's Formulary.class_s (Library/Homebrew/formulary.rb)
// step for step. Capitalize, upcase the alphanumeric after each separator. Drop
// the separator, turn "+" into "x", then turn the first "@" followed by a digit
// into "AT".
func brewClassS(name string) string {
	if name == "" {
		return ""
	}
	s := strings.ToUpper(name[:1]) + strings.ToLower(name[1:])
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if strings.IndexByte("-_. \t\n\r\f\v", c) >= 0 && i+1 < len(s) && isASCIIAlnum(s[i+1]) {
			b.WriteString(strings.ToUpper(s[i+1 : i+2]))
			i++
			continue
		}
		b.WriteByte(c)
	}
	s = strings.ReplaceAll(b.String(), "+", "x")
	for i := 1; i+1 < len(s); i++ {
		if s[i] == '@' && s[i+1] >= '0' && s[i+1] <= '9' {
			return s[:i] + "AT" + s[i+1:]
		}
	}
	return s
}

func isASCIIAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}
