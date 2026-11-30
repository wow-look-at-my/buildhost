// private_install.go builds the install commands of a private project.

package web

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/wow-look-at-my/buildhost/internal/repackage"
)

// privateTokenNote opens every private command block.
const privateTokenNote = "# TOKEN is a buildhost token that can read this project."

// buildPrivateInstallInfo assembles the commands of a private project. Each
// sends $TOKEN. The public tap and the public APT and npm forms never list a
// private project, so the public commands answer "not found".
func buildPrivateInstallInfo(r *http.Request, project, version string, hasBinary bool, formula string) *installInfo {
	oci := "oci." + r.Host
	info := &installInfo{
		Private:   true,
		HasBinary: hasBinary,
		Docker: lines(privateTokenNote,
			fmt.Sprintf(`printf '%%s' "$TOKEN" | docker login %s -u x --password-stdin`, oci),
			"docker pull "+oci+"/"+project+":"+version),
	}
	if !hasBinary {
		return info
	}
	brew := serviceBase(r, "brew")
	info.Curl = lines(privateTokenNote,
		fmt.Sprintf(`curl -fLO -H "Authorization: Bearer $TOKEN" %q`, dlURL(r, project, "", "linux", "amd64", "raw")))
	info.Brew = lines(privateTokenNote,
		fmt.Sprintf("brew trust %q", brew+"/private/tap.git"),
		fmt.Sprintf(`git config --global "http.%s/private/.extraHeader" "Authorization: Basic $(printf 'x:%%s' "$TOKEN" | base64 | tr -d '\n')"`, brew),
		fmt.Sprintf("brew tap --custom-remote pazer/build %q", brew+"/private/tap.git"),
		`brew update-reset "$(brew --repository pazer/build)"`,
		"brew install "+repackage.BrewDependency(formula))
	npm := serviceBase(r, "npm")
	info.Npm = lines(privateTokenNote,
		fmt.Sprintf(`npm config set "//%s/:_authToken" "$TOKEN"`, strings.TrimPrefix(strings.TrimPrefix(npm, "https://"), "http://")),
		"npm install @buildhost/"+project+" --registry "+npm)
	info.Apt = lines(privateTokenNote,
		fmt.Sprintf(`curl -fsSL -H "Authorization: Bearer $TOKEN" %s/install.sh \`, serviceURL(r, "apt", project)),
		`  | sudo BUILDHOST_TOKEN="$TOKEN" sh`,
		"sudo apt-get install "+repackage.DebPackageName(project))
	return info
}

func lines(l ...string) string { return strings.Join(l, "\n") }
