// Behavior tests for .github/actions/lib/branch.ts: the branch a publish records is a branch name for each kind of run.

import assert from 'node:assert';
import { publishBranch } from '../../.github/actions/lib/branch.ts';
import { globalsOf } from './fakes.ts';

function branchOf(github: object, payload: object | undefined, inputs: Record<string, string> = {}): string {
	return publishBranch(globalsOf({ github, context: { payload }, inputs }));
}

const pullRequest = { pull_request: { number: 385, head: { ref: 'feature/x' } } };

assert.strictEqual(branchOf({ ref_type: 'branch', ref_name: 'main' }, {}), 'main', 'a branch run records its branch');
assert.strictEqual(branchOf({ ref_type: 'branch', ref_name: '385/merge' }, pullRequest), 'feature/x', 'a pull request run records its head branch, not the merge ref');
assert.strictEqual(branchOf({ ref_type: 'tag', ref_name: 'v1.2.3' }, {}), '', 'a tag run is for no branch');
assert.strictEqual(branchOf({ ref_type: 'tag', ref_name: 'v1.2.3' }, {}, { git_branch: 'release' }), 'release', 'the git_branch input wins');
assert.strictEqual(branchOf({ ref_type: 'branch', ref_name: '385/merge' }, pullRequest, { git_branch: 'release' }), 'release', 'the git_branch input wins over the pull request');
assert.strictEqual(branchOf({ ref_name: 'main' }, undefined), 'main', 'a run with no event payload records its ref name');

console.log('branch: all checks passed');
