// The branch a publish records with a release.

import type { ActionGlobals } from './action-globals.ts';

/**
 * The git_branch input, else the branch the run is for. A pull request run
 * names its head branch, because its ref name is "<number>/merge". A tag run
 * is for no branch, so its release records none.
 */
export function publishBranch(g: Pick<ActionGlobals, 'github' | 'context' | 'inputs'>): string {
	const given = String(g.inputs.git_branch || '');
	if (given) return given;
	const pr = g.context.payload?.pull_request as { head?: { ref?: string } } | undefined;
	if (pr?.head?.ref) return pr.head.ref;
	if (g.github.ref_type === 'tag') return '';
	return String(g.github.ref_name || '');
}
