// deb.go holds the deb code.

package repackage

import _ "embed"

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/wow-look-at-my/buildhost/internal/db"
)

func init() { Register(&Deb{}) }

type Deb struct{}

func (d *Deb) Format() Format { return FormatDeb }

func (d *Deb) Applicable(a db.Artifact) bool {
	return a.OS == db.OSLinux && !a.Kind.ServedViaDockerOnly()
}

func (d *Deb) Repackage(ctx context.Context, input Input) (*Output, error) {
	arch := debArch(input.Artifact.Arch)
	version := strings.TrimPrefix(input.Release.Version, "v")
	if version == "" {
		version = fmt.Sprintf("%d", input.Release.VersionNum)
	}

	// A buildhost project name may be slash-namespaced (e.g. "myrepo/server"),
	pkgName := DebPackageName(input.Project.Name)

	installDir := "/usr/bin/"
	switch input.Artifact.Kind {
	case db.KindLibrary:
		installDir = fmt.Sprintf("/usr/lib/%s/", pkgName)
	case db.KindAssets:
		installDir = fmt.Sprintf("/usr/share/%s/", pkgName)
	case db.KindArchive:
		installDir = fmt.Sprintf("/usr/share/%s/", pkgName)
	}

	controlContent := fmt.Sprintf(
		"Package: %s\nVersion: %s\nArchitecture: %s\nMaintainer: %s\nDescription: %s\nSection: utils\nPriority: optional\n",
		pkgName, version, arch,
		sanitizeControlField(firstNonEmpty(input.Project.Homepage, "unknown")),
		sanitizeControlField(firstNonEmpty(input.Project.Description, input.Project.Name)))
	dependsLine, err := DebDependsLine(input.Project)
	if err != nil {
		return nil, err
	}
	controlContent += dependsLine

	// The deb materialization of the packaging-agnostic create_service
	withService := input.Project.CreateService && input.Artifact.Kind == db.KindBinary

	controlEntries := []tarEntry{{
		Name: "./control",
		Data: []byte(controlContent),
		Mode: 0o644,
	}}
	var installArgs, removeArgs []string
	if input.Artifact.Kind == db.KindBinary {
		installArgs, removeArgs = input.Project.InstallArgs, input.Project.RemoveArgs
	}
	postinst, prerm, err := debMaintainerScripts(pkgName, withService, installArgs, removeArgs)
	if err != nil {
		return nil, fmt.Errorf("project %s: %w", input.Project.Name, err)
	}
	if postinst != "" {
		controlEntries = append(controlEntries, tarEntry{Name: "./postinst", Data: []byte(postinst), Mode: 0o755})
	}
	if prerm != "" {
		controlEntries = append(controlEntries, tarEntry{Name: "./prerm", Data: []byte(prerm), Mode: 0o755})
	}
	controlTar, err := buildTarGZ(controlEntries)
	if err != nil {
		return nil, fmt.Errorf("build control.tar.gz: %w", err)
	}

	fileName := pkgName
	if input.Artifact.Kind == db.KindLibrary {
		fileName = input.Artifact.Filename
		if fileName == "" {
			fileName = "lib" + pkgName + ".so"
		}
	}

	mode := int64(0o644)
	if input.Artifact.Kind == db.KindBinary {
		mode = 0o755
	}

	// A Cosmopolitan APE binary cannot be run from a root-owned /usr/bin entry
	artifactReader := input.Reader
	var launcher []byte
	if input.Artifact.Kind == db.KindBinary {
		isAPE, rest, err := peekAPE(artifactReader)
		if err != nil {
			return nil, fmt.Errorf("inspect artifact: %w", err)
		}
		artifactReader = rest
		if isAPE {
			installDir = fmt.Sprintf("/usr/lib/%s/", pkgName)
			script, err := debAPELauncher(pkgName, version)
			if err != nil {
				return nil, err
			}
			launcher = []byte(script)
		}
	}

	var extraEntries []tarEntry
	if launcher != nil {
		extraEntries = append(extraEntries, tarEntry{
			Name: "./usr/bin/" + pkgName,
			Data: launcher,
			Mode: 0o755,
		})
	}
	if withService {
		unit, err := DebServiceUnit(pkgName, firstNonEmpty(input.Project.Description, pkgName), input.Project.ServiceArgs)
		if err != nil {
			return nil, err
		}
		extraEntries = append(extraEntries, tarEntry{
			Name: "." + DebServiceUnitPath(pkgName),
			Data: []byte(unit),
			Mode: 0o644,
		})
	}

	// dpkg creates no leading directories of its own, so a package installing
	var preEntries []tarEntry
	if installDir != "/usr/bin/" {
		preEntries = append(preEntries, tarEntry{Name: "." + installDir, Mode: 0o755, Dir: true})
	}
	entryName := "." + installDir + fileName

	// The ar header of data.tar.gz names its exact length. A first pass compresses the member into a counter.
	var counter countingWriter
	if err := streamDebData(&counter, ctxReader{ctx, artifactReader}, entryName, input.Size, mode, preEntries, extraEntries); err != nil {
		return nil, err
	}
	dataLen := counter.n
	second, err := reopenInput(input)
	if err != nil {
		return nil, fmt.Errorf("reopen the artifact for the deb data member: %w", err)
	}

	debBinary := []byte("2.0\n")
	filename := fmt.Sprintf("%s_%s_%s.deb", pkgName, version, arch)

	r := streamPipe(func(w io.Writer) error {
		defer second.Close()
		if _, err := io.WriteString(w, "!<arch>\n"); err != nil {
			return err
		}
		if err := writeArMember(w, "debian-binary", bytes.NewReader(debBinary), int64(len(debBinary))); err != nil {
			return err
		}
		if err := writeArMember(w, "control.tar.gz", bytes.NewReader(controlTar), int64(len(controlTar))); err != nil {
			return err
		}
		return writeArMemberFunc(w, "data.tar.gz", dataLen, func(mw io.Writer) error {
			return streamDebData(mw, ctxReader{ctx, second}, entryName, input.Size, mode, preEntries, extraEntries)
		})
	})

	return &Output{
		Reader:   r,
		Filename: filename,
		Size:     SizeUnknown,
	}, nil
}

// streamDebData writes the data tar.gz (the artifact at name, then any extra
// small entries such as the create_service systemd unit) to w. An empty extra
// list produces the exact single-entry member of before, so flag-off debs stay
// byte-identical.
func streamDebData(w io.Writer, r io.Reader, name string, size, mode int64, pre, extra []tarEntry) error {
	gw := gzip.NewWriter(w)
	tw := tar.NewWriter(gw)
	for _, e := range pre {
		if err := tw.WriteHeader(debTarHeader(e)); err != nil {
			return fmt.Errorf("write data tar header %q: %w", e.Name, err)
		}
		if !e.Dir {
			if _, err := tw.Write(e.Data); err != nil {
				return fmt.Errorf("write data entry %q: %w", e.Name, err)
			}
		}
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Size: size, Mode: mode}); err != nil {
		return fmt.Errorf("write data tar header: %w", err)
	}
	if err := copyInChunks(tw, r); err != nil {
		return fmt.Errorf("write data: %w", err)
	}
	for _, e := range extra {
		if err := tw.WriteHeader(debTarHeader(e)); err != nil {
			return fmt.Errorf("write data tar header %q: %w", e.Name, err)
		}
		if !e.Dir {
			if _, err := tw.Write(e.Data); err != nil {
				return fmt.Errorf("write data entry %q: %w", e.Name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gw.Close()
}

// DebLayoutVersion names the byte layout of a generated deb.
const DebLayoutVersion = "fixed-chunks-1"

// debChunk is the size of each write the data member's compressor sees.
const debChunk = 32 << 10

// copyInChunks copies r to w in writes of exactly debChunk bytes, and a
// shorter last one. The gzip output depends on how its input is cut into
// writes, and both passes read the artifact through different readers.
func copyInChunks(w io.Writer, r io.Reader) error {
	buf := make([]byte, debChunk)
	for {
		n, err := io.ReadFull(r, buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// countingWriter discards its input and counts it.
type countingWriter struct{ n int64 }

func (c *countingWriter) Write(p []byte) (int, error) {
	c.n += int64(len(p))
	return len(p), nil
}

// ctxReader stops a read once ctx ends, so a client that hangs up stops the work.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// reopenInput opens the artifact stream of input again from its first byte.
func reopenInput(input Input) (io.ReadCloser, error) {
	if input.Reopen != nil {
		rc, size, err := input.Reopen()
		if err != nil {
			return nil, err
		}
		if size != input.Size {
			rc.Close()
			return nil, fmt.Errorf("the artifact stream changed length: %d, then %d", input.Size, size)
		}
		return rc, nil
	}
	seeker, ok := input.Reader.(io.ReadSeeker)
	if !ok {
		return nil, fmt.Errorf("the input has no Reopen and its reader cannot seek")
	}
	if _, err := seeker.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return io.NopCloser(seeker), nil
}

// writeArMemberFunc writes an ar member of size bytes whose body body writes.
// A body that writes another length fails, because the header is already out.
func writeArMemberFunc(w io.Writer, name string, size int64, body func(io.Writer) error) error {
	if err := writeArHeader(w, name, size); err != nil {
		return err
	}
	cw := &countingPassWriter{w: w}
	if err := body(cw); err != nil {
		return err
	}
	if cw.n != size {
		return fmt.Errorf("ar member %s: wrote %d bytes, the header says %d", name, cw.n, size)
	}
	return writeArPad(w, size)
}

// countingPassWriter counts what it passes to w.
type countingPassWriter struct {
	w io.Writer
	n int64
}

func (c *countingPassWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func DebServiceUnitPath(pkgName string) string {
	return "/usr/lib/systemd/user/" + pkgName + ".service"
}

// DebServiceUnit renders the systemd USER unit of a create_service deb.
// Its ExecStart line passes args to the binary.
func DebServiceUnit(pkgName, description string, args []string) (string, error) {
	if err := db.ValidateServiceArgs(args); err != nil {
		return "", err
	}
	var execArgs strings.Builder
	for _, arg := range args {
		execArgs.WriteByte(' ')
		execArgs.WriteString(systemdQuote(arg))
	}
	return fmt.Sprintf(debServiceUnitToml, sanitizeControlField(description), pkgName, execArgs.String()), nil
}

// systemdQuote writes arg as one double-quoted word of an ExecStart line.
// systemd expands "%" and "$" before it splits the line, so both are doubled.
func systemdQuote(arg string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`)
	return `"` + r.Replace(arg) + `"`
}

type tarEntry struct {
	Name string
	Data []byte
	Mode int64
	// Dir marks a directory entry. dpkg does not create leading directories
	Dir bool
}

func buildTarGZ(entries []tarEntry) ([]byte, error) {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)

	for _, e := range entries {
		if err := tw.WriteHeader(&tar.Header{
			Name: e.Name,
			Size: int64(len(e.Data)),
			Mode: e.Mode,
		}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(e.Data); err != nil {
			return nil, err
		}
	}

	tw.Close()
	gw.Close()
	return buf.Bytes(), nil
}

func writeArMember(w io.Writer, name string, body io.Reader, size int64) error {
	if err := writeArHeader(w, name, size); err != nil {
		return err
	}
	if _, err := io.Copy(w, body); err != nil {
		return err
	}
	return writeArPad(w, size)
}

func writeArHeader(w io.Writer, name string, size int64) error {
	header := fmt.Sprintf("%-16s%-12d%-6d%-6d%-8s%-10d`\n",
		name, 0, 0, 0, "100644", size)
	_, err := io.WriteString(w, header)
	return err
}

// writeArPad ends an odd-length member on an even offset, as ar requires.
func writeArPad(w io.Writer, size int64) error {
	if size%2 == 0 {
		return nil
	}
	_, err := io.WriteString(w, "\n")
	return err
}

// debScriptHeader starts every maintainer script.
const debScriptHeader = "#!/bin/sh\nset -e\n"

// debMaintainerScripts renders the postinst and the prerm of a deb. The
// postinst runs /usr/bin/<pkg> with installArgs, then enables the
// create_service unit. The prerm disables the unit, then runs /usr/bin/<pkg>
// with removeArgs. A script with no job is "", and the deb then ships none.
func debMaintainerScripts(pkgName string, withService bool, installArgs, removeArgs []string) (postinst, prerm string, err error) {
	if err := db.ValidateInstallArgs(installArgs); err != nil {
		return "", "", err
	}
	if err := db.ValidateRemoveArgs(removeArgs); err != nil {
		return "", "", err
	}
	var post, pre []string
	if len(installArgs) > 0 {
		post = append(post, debHook(pkgName, "postinst", "configure", installArgs))
	}
	if withService {
		post = append(post, fmt.Sprintf(debPostinstServiceSh, pkgName, pkgName))
		pre = append(pre, fmt.Sprintf(debPrermServiceSh, pkgName))
	}
	if len(removeArgs) > 0 {
		pre = append(pre, debHook(pkgName, "prerm", "remove", removeArgs))
	}
	return debScript(post), debScript(pre), nil
}

func debScript(blocks []string) string {
	if len(blocks) == 0 {
		return ""
	}
	return debScriptHeader + strings.Join(blocks, "")
}

// debHook renders the block of a maintainer script that runs /usr/bin/<pkg>
// with args when the script's first argument is when. A failure prints one
// line to stderr and does not fail dpkg, so a broken hook cannot wedge apt.
func debHook(pkgName, script, when string, args []string) string {
	bin := "/usr/bin/" + pkgName
	command := bin
	for _, arg := range args {
		command += " " + shellQuote(arg)
	}
	message := shellQuote(pkgName + " " + script + ": " + bin + " " + strings.Join(args, " "))
	return strings.NewReplacer("{{when}}", when, "{{command}}", command, "{{message}}", message).Replace(debHookSh)
}

func debArch(a db.Arch) string {
	switch a {
	case db.ArchAMD64:
		return "amd64"
	case db.ArchARM64:
		return "arm64"
	case db.Arch386:
		return "i386"
	case db.ArchARM:
		return "armhf"
	default:
		return string(a)
	}
}

// DebPackageName converts a buildhost project name into a valid Debian package
func DebPackageName(project string) string {
	return strings.NewReplacer("/", "-", "_", "-").Replace(project)
}

// DebDependsLine renders the project's depends and apt_depends as a "Depends:"
// control line with its newline, or "" when the project declares none. The deb
// and the APT Packages entry both use it, so they always agree. Each buildhost
// project in depends appears as its deb package name, ahead of apt_depends.
func DebDependsLine(p db.Project) (string, error) {
	if err := db.ValidateAptDepends(p.AptDepends); err != nil {
		return "", fmt.Errorf("project %s: %w", p.Name, err)
	}
	var relations []string
	for _, dep := range p.DependsOn() {
		relations = append(relations, DebPackageName(dep))
	}
	if p.AptDepends != "" {
		relations = append(relations, p.AptDepends)
	}
	if len(relations) == 0 {
		return "", nil
	}
	line := strings.Join(relations, ", ")
	if err := db.ValidateAptDepends(line); err != nil {
		return "", fmt.Errorf("project %s: %w", p.Name, err)
	}
	return "Depends: " + line + "\n", nil
}

func sanitizeControlField(s string) string {
	return strings.NewReplacer("\n", " ", "\r", " ").Replace(s)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// debTarHeader renders a tarEntry as a tar header, distinguishing directories
// (no payload, TypeDir) from regular files.
func debTarHeader(e tarEntry) *tar.Header {
	if e.Dir {
		return &tar.Header{Name: e.Name, Typeflag: tar.TypeDir, Mode: e.Mode}
	}
	return &tar.Header{Name: e.Name, Size: int64(len(e.Data)), Mode: e.Mode}
}

//go:embed deb-service-unit.toml
var debServiceUnitToml string

//go:embed deb-postinst-service.sh
var debPostinstServiceSh string

//go:embed deb-prerm-service.sh
var debPrermServiceSh string

//go:embed deb-hook.sh
var debHookSh string
