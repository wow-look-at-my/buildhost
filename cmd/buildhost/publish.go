// publish.go holds the publish code.

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/spf13/cobra"

	"github.com/wow-look-at-my/buildhost/internal/uploadclient"
	"github.com/wow-look-at-my/go-containers/set"
)

func init() {
	rootCmd.AddCommand(publishCmd)
}

var publishCmd = &cobra.Command{
	Use:   "publish",
	Short: "Publish artifacts to the registry",
	RunE:  runPublish,
}

func init() {
	publishCmd.Flags().String("server", "", "Registry server URL")
	publishCmd.Flags().String("token", "", "API token")
	publishCmd.Flags().String("project", "", "Project name")
	publishCmd.Flags().String("version", "", "Version (auto-assigned if omitted for auto-versioned projects)")
	publishCmd.Flags().String("os", "", "Target OS: one name, a comma-separated list (linux,darwin,windows), or cosmo/any for all of linux+darwin+windows")
	publishCmd.Flags().String("arch", "", "Target architecture: one name, a comma-separated list, or any for amd64+arm64")
	publishCmd.Flags().String("kind", "binary", "Artifact kind (binary, library, assets, archive)")
	publishCmd.Flags().String("artifact", "", "Path to artifact file")
	publishCmd.Flags().String("git-branch", "", "Git branch")
	publishCmd.Flags().String("git-commit", "", "Git commit")
	publishCmd.Flags().String("oci-user", "", "Run-as user for synthesized OCI images (uid[:gid] or name[:group]); default is root")
	publishCmd.Flags().String("apt-depends", "", `Debian Depends for the project's deb, e.g. "bubblewrap | docker.io". An empty value clears it. An absent flag leaves it untouched`)
	publishCmd.Flags().StringSlice("depends", nil, `Buildhost projects the project's packages depend on, comma-separated or repeated, e.g. "ascii-timeline". apt and brew install them too. An empty value clears it. An absent flag leaves it untouched`)
	publishCmd.Flags().StringArray("service-arg", nil, `An argument the project's service starts the binary with. Repeat it once per argument, in order. An empty value clears the list. An absent flag leaves it untouched`)
	publishCmd.Flags().StringArray("install-arg", nil, `An argument the deb's postinst runs the binary with, as root, at install. Repeat it once per argument, in order. An empty value clears the list. An absent flag leaves it untouched`)
	publishCmd.Flags().StringArray("remove-arg", nil, `An argument the deb's prerm runs the binary with, as root, at removal. Repeat it once per argument, in order. An empty value clears the list. An absent flag leaves it untouched`)
	publishCmd.Flags().String("manifest", "", "Path to release manifest (TOML)")
	publishCmd.Flags().Bool("draft", false, "Upload without publishing: the release stays out of latest/branch resolution and every package manager, downloadable only by its exact version")
	addChunkSizeFlag(publishCmd)
}

type manifest struct {
	Server    string `toml:"server"`
	Token     string `toml:"token"`
	Project   string `toml:"project"`
	Version   string `toml:"version"`
	GitBranch string `toml:"git_branch"`
	GitCommit string `toml:"git_commit"`
	Notes     string `toml:"notes"`
	OciUser   string `toml:"oci_user"`
	// AptDepends is sent only when the manifest names it.
	AptDepends *string `toml:"apt_depends"`
	// Depends is sent only when the manifest names it.
	Depends *[]string `toml:"depends"`
	// ServiceArgs is sent only when the manifest names it.
	ServiceArgs *[]string `toml:"service_args"`
	// InstallArgs is sent only when the manifest names it.
	InstallArgs *[]string `toml:"install_args"`
	// RemoveArgs is sent only when the manifest names it.
	RemoveArgs *[]string          `toml:"remove_args"`
	Artifacts  []manifestArtifact `toml:"artifact"`
}

type manifestArtifact struct {
	OS       string `toml:"os"`
	Arch     string `toml:"arch"`
	Kind     string `toml:"kind"`
	Path     string `toml:"path"`
	Filename string `toml:"filename"`
}

func runPublish(cmd *cobra.Command, _ []string) error {
	manifestPath, _ := cmd.Flags().GetString("manifest")
	if manifestPath != "" {
		return publishFromManifest(cmd, manifestPath)
	}
	return publishSingle(cmd)
}

func publishSingle(cmd *cobra.Command) error {
	serverURL, _ := cmd.Flags().GetString("server")
	token, _ := cmd.Flags().GetString("token")
	project, _ := cmd.Flags().GetString("project")
	version, _ := cmd.Flags().GetString("version")
	osStr, _ := cmd.Flags().GetString("os")
	archStr, _ := cmd.Flags().GetString("arch")
	kind, _ := cmd.Flags().GetString("kind")
	artifactPath, _ := cmd.Flags().GetString("artifact")
	gitBranch, _ := cmd.Flags().GetString("git-branch")
	gitCommit, _ := cmd.Flags().GetString("git-commit")
	ociUser, _ := cmd.Flags().GetString("oci-user")
	draft, _ := cmd.Flags().GetBool("draft")

	if serverURL == "" || token == "" || project == "" || artifactPath == "" || osStr == "" || archStr == "" {
		return fmt.Errorf("--server, --token, --project, --artifact, --os, and --arch are required")
	}

	release := map[string]any{
		"version":    version,
		"git_branch": gitBranch,
		"git_commit": gitCommit,
		"oci_user":   ociUser,
		"draft":      draft,
	}
	if cmd.Flags().Changed("apt-depends") {
		release["apt_depends"], _ = cmd.Flags().GetString("apt-depends")
	}
	if cmd.Flags().Changed("depends") {
		deps, _ := cmd.Flags().GetStringSlice("depends")
		// An empty flag clears the list, so it must send [] rather than null.
		release["depends"] = append([]string{}, deps...)
	}
	argFlags := []struct{ flag, field string }{
		{"service-arg", "service_args"},
		{"install-arg", "install_args"},
		{"remove-arg", "remove_args"},
	}
	for _, f := range argFlags {
		if !cmd.Flags().Changed(f.flag) {
			continue
		}
		values, _ := cmd.Flags().GetStringArray(f.flag)
		// An empty value is dropped, so a lone empty flag sends [] and clears the list.
		args := []string{}
		for _, v := range values {
			if v != "" {
				args = append(args, v)
			}
		}
		release[f.field] = args
	}
	releaseBody, _ := json.Marshal(release)
	resp, err := doRequest("POST", serverURL+"/api/v1/projects/"+project+"/releases", token, bytes.NewReader(releaseBody))
	if err != nil {
		return fmt.Errorf("create release: %w", err)
	}

	rel, err := createdRelease(resp)
	if err != nil {
		return err
	}
	if rel.Version == "" {
		rel.Version = version
	}

	up, err := newUploader(cmd, serverURL, token)
	if err != nil {
		return err
	}

	url := fmt.Sprintf("%s/api/v1/projects/%s/releases/%s/artifacts/%s/%s?kind=%s",
		serverURL, project, rel.Version, osStr, archStr, kind)
	resp, err = up.Upload("PUT", url, nil, artifactPath)
	if err != nil {
		return fmt.Errorf("upload artifact: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("upload failed: %s", resp.Status)
	}

	fmt.Printf("uploaded %s/%s %s/%s\n", project, rel.Version, osStr, archStr)

	// A draft stops here by design. It stays unpublished, so latest/branch
	// resolution and every package manager ignore it, and retention keeps it
	// rather than sweeping it as an abandoned upload. Print the exact-version
	// URL, which is the only way to reach it.
	if draft {
		fmt.Printf("draft %s/%s (not published)\n", project, rel.Version)
		fmt.Printf("download: %s?project=%s&v=%s&os=%s&arch=%s\n",
			strings.Replace(serverURL, "://", "://static.", 1)+"/file", project, rel.Version, osStr, archStr)
		return nil
	}

	// Publish the release, exactly like manifest mode: an unpublished release
	resp, err = doRequest("POST", fmt.Sprintf("%s/api/v1/projects/%s/releases/%s/publish", serverURL, project, rel.Version), token, nil)
	if err != nil {
		return fmt.Errorf("publish release: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("publish failed: %s", resp.Status)
	}

	fmt.Printf("published %s/%s\n", project, rel.Version)
	return nil
}

func publishFromManifest(cmd *cobra.Command, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read manifest: %w", err)
	}

	var m manifest
	if err := toml.Unmarshal(data, &m); err != nil {
		return fmt.Errorf("parse manifest: %w", err)
	}

	release := map[string]any{
		"version":    m.Version,
		"git_branch": m.GitBranch,
		"git_commit": m.GitCommit,
		"notes":      m.Notes,
		"oci_user":   m.OciUser,
	}
	if m.AptDepends != nil {
		release["apt_depends"] = *m.AptDepends
	}
	if m.Depends != nil {
		release["depends"] = *m.Depends
	}
	if m.ServiceArgs != nil {
		release["service_args"] = *m.ServiceArgs
	}
	if m.InstallArgs != nil {
		release["install_args"] = *m.InstallArgs
	}
	if m.RemoveArgs != nil {
		release["remove_args"] = *m.RemoveArgs
	}
	releaseBody, _ := json.Marshal(release)
	resp, err := doRequest("POST", m.Server+"/api/v1/projects/"+m.Project+"/releases", m.Token, bytes.NewReader(releaseBody))
	if err != nil {
		return fmt.Errorf("create release: %w", err)
	}
	rel, err := createdRelease(resp)
	if err != nil {
		return err
	}
	if rel.Version == "" {
		rel.Version = m.Version
	}

	up, err := newUploader(cmd, m.Server, m.Token)
	if err != nil {
		return err
	}

	// When the server supports hash-reference uploads, byte-identical manifest
	canHashRef := up.SupportsUploadBySHA256()
	type blobGroup struct{ sum, kind string }
	uploaded := set.New[blobGroup]()

	baseDir := filepath.Dir(path)
	for _, a := range m.Artifacts {
		artifactPath := a.Path
		if !filepath.IsAbs(artifactPath) {
			artifactPath = filepath.Join(baseDir, artifactPath)
		}

		kind := a.Kind
		if kind == "" {
			kind = "binary"
		}

		url := fmt.Sprintf("%s/api/v1/projects/%s/releases/%s/artifacts/%s/%s?kind=%s",
			m.Server, m.Project, rel.Version, a.OS, a.Arch, kind)

		var header map[string]string
		if a.Filename != "" {
			header = map[string]string{"X-Artifact-Filename": a.Filename}
		}

		var group blobGroup
		if canHashRef {
			sum, err := uploadclient.FileSHA256(artifactPath)
			if err != nil {
				return fmt.Errorf("hash %s: %w", artifactPath, err)
			}
			group = blobGroup{sum, kind}
			if uploaded.Contains(group) {
				resp, err := up.UploadByHash("PUT", url, header, sum)
				if err != nil {
					return fmt.Errorf("upload %s/%s: %w", a.OS, a.Arch, err)
				}
				resp.Body.Close()
				switch resp.StatusCode {
				case http.StatusCreated:
					fmt.Printf("registered %s/%s %s/%s (existing blob, no bytes sent)\n", m.Project, rel.Version, a.OS, a.Arch)
					continue
				case http.StatusConflict:
					return fmt.Errorf("upload %s/%s failed: %s", a.OS, a.Arch, resp.Status)
				default:
					fmt.Printf("hash-reference upload for %s/%s returned %s; sending full upload\n", a.OS, a.Arch, resp.Status)
				}
			}
		}

		resp, err := up.Upload("PUT", url, header, artifactPath)
		if err != nil {
			return fmt.Errorf("upload %s/%s: %w", a.OS, a.Arch, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			return fmt.Errorf("upload %s/%s failed: %s", a.OS, a.Arch, resp.Status)
		}
		if canHashRef {
			uploaded.Add(group)
		}

		fmt.Printf("uploaded %s/%s %s/%s\n", m.Project, rel.Version, a.OS, a.Arch)
	}

	resp, err = doRequest("POST", fmt.Sprintf("%s/api/v1/projects/%s/releases/%s/publish", m.Server, m.Project, rel.Version), m.Token, nil)
	if err != nil {
		return fmt.Errorf("publish release: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("publish failed: %s", resp.Status)
	}

	fmt.Printf("published %s/%s\n", m.Project, rel.Version)
	return nil
}

type createdReleaseBody struct{ Version string }

// createdRelease reads a release-create answer. A refusal carries the server's reason, such as an unknown dependency.
func createdRelease(resp *http.Response) (createdReleaseBody, error) {
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return createdReleaseBody{}, fmt.Errorf("read release-create answer: %w", err)
	}
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusConflict {
		return createdReleaseBody{}, fmt.Errorf("create release failed: %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	var rel createdReleaseBody
	json.Unmarshal(body, &rel)
	return rel, nil
}

func doRequest(method, url, token string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	return http.DefaultClient.Do(req)
}
