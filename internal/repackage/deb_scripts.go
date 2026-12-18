// deb_scripts.go holds the maintainer scripts of a generated deb.

package repackage

import _ "embed"

import (
	"fmt"
	"strings"

	"github.com/wow-look-at-my/buildhost/internal/db"
)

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

//go:embed deb-postinst-service.sh
var debPostinstServiceSh string

//go:embed deb-prerm-service.sh
var debPrermServiceSh string

//go:embed deb-hook.sh
var debHookSh string
