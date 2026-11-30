// brew_tapnames.go holds the rule that names each formula in the tap.

package repackage

import "github.com/wow-look-at-my/go-containers/set"

// BrewTapFormulaNames maps each project with a formula to its tap formula
// name. The name is the project's folded name, except for the only formula
// under a root that has no formula of its own. That formula takes the topmost
// such root's folded name. A repo whose one binary is not named after it
// publishes as "<repo>/<binary>", and installs as "<repo>". A root name that
// another formula already folds to stays with that formula.
func BrewTapFormulaNames(projects []string) map[string]string {
	own := set.New[string]()
	folded := set.New[string]()
	nested := map[string]int{}
	for _, p := range projects {
		own.Add(p)
		folded.Add(BrewFormulaName(p))
		for i := 1; i < len(p); i++ {
			if p[i] == '/' {
				nested[p[:i]]++
			}
		}
	}
	names := make(map[string]string, len(projects))
	for _, p := range projects {
		names[p] = BrewFormulaName(p)
		for i := 1; i < len(p); i++ {
			if p[i] != '/' {
				continue
			}
			root := p[:i]
			if own.Contains(root) || nested[root] != 1 || folded.Contains(BrewFormulaName(root)) {
				continue
			}
			names[p] = BrewFormulaName(root)
			break
		}
	}
	return names
}
