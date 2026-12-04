// The service_args input of the publish actions: one argument per line.

/** Splits a service_args input into arguments: each non-empty line, trimmed. An empty input is null, which sends no field and leaves the stored list untouched. */
export function serviceArgsList(raw: string): string[] | null {
	const args = raw.split(/\r?\n/).map((a) => a.trim()).filter((a) => a.length > 0);
	return args.length > 0 ? args : null;
}
